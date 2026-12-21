package render

import (
	"errors"
	"fmt"
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// OceanConfig controls the camera-centred ocean mesh. Grid is the number
// of intervals along each axis, rounded up to even. Defaults are 128
// intervals, a 2500 metre radius and wave amplitude 1.
type OceanConfig struct {
	RayTracing                   bool // include the moving wave surface in ray queries
	Grid                         int
	Radius, Amplitude, WindAngle float32 // wind angle in radians in XZ
}

// OceanFrame positions the surface in packet space. Origin is the absolute
// XZ coordinate of the packet origin, keeping swells stable across rebases.
// Bed returns terrain Y at packet coordinates x,z. Nil means deep water.
type OceanFrame struct {
	Channel []WaterNode
	Wakes   []Wake
	Center  mgl32.Vec3
	Origin  [2]float64
	Seconds float64
	Bed     func(x, z float32) float32
}

const waveCount = 8

type wavePhase struct{ sin, cos float64 }
type swell struct{ x, z, k, speed, height, phase, lagSin, lagCos float64 }

// Ocean owns a reusable raster mesh and material. Update it once per frame
// on the render thread, before Render. RayTracing opts into refitting the wave mesh.
type Ocean struct {
	r             *Renderer
	mesh          gfx.MeshID
	mat           gfx.MaterialID
	detail        gfx.TextureID
	wind          [2]float64
	chop          float64
	axis          []float32
	data, scratch []byte
	live          liveGeometry
	waves         [waveCount]swell
	columns       [][waveCount]wavePhase
}

const oceanShader = "trogon.ocean"

func (r *Renderer) NewOcean(cfg OceanConfig) (*Ocean, error) {
	if r.closed {
		return nil, gfx.ErrClosed
	}
	if cfg.Grid == 0 {
		cfg.Grid = 128
	}
	if cfg.Radius == 0 {
		cfg.Radius = 2500
	}
	if cfg.Amplitude == 0 {
		cfg.Amplitude = 1
	}
	if cfg.Grid < 16 || cfg.Grid > 512 || !(cfg.Radius >= 64 && cfg.Radius <= 100000 && cfg.Amplitude > 0 && cfg.Amplitude <= 10 && math.Abs(float64(cfg.WindAngle)) < 1e6) {
		return nil, fmt.Errorf("render: invalid ocean grid or wave parameters")
	}
	if !r.oceanRegistered {
		source, ok := builtinFile("ocean.wgsl")
		if !ok {
			return nil, fmt.Errorf("render: missing ocean shader")
		}
		if err := r.RegisterShader(r.MaterialProgram(oceanShader, source)); err != nil {
			return nil, err
		}
		r.oceanRegistered = true
	}
	n := (cfg.Grid + 1) / 2
	width := n*2 + 1
	o := &Ocean{r: r, axis: make([]float32, width), columns: make([][waveCount]wavePhase, width), data: make([]byte, width*width*meshVertexStride)}
	o.wind = [2]float64{math.Cos(float64(cfg.WindAngle)), math.Sin(float64(cfg.WindAngle))}
	// Cap the sum of horizontal steepness to keep even storm settings
	// from folding the surface over itself.
	var steepness float64
	for j, band := range [waveCount]struct{ length, angle, height, phase float64 }{
		{37, .16, .61, 1.42}, {22, -.27, .46, -.52}, {14, .04, .32, 1.67},
		{11, .78, .145, 3.7}, {8.4, -.48, .161, .62}, {6.1, .28, .10, 2.81},
		{4.3, -1.04, .062, 4.11}, {3.1, .57, .039, 1.5},
	} {
		a := float64(cfg.WindAngle) + band.angle
		k := 2 * math.Pi / band.length
		speed := math.Sqrt(9.81 * k)
		h := float64(cfg.Amplitude) * band.height
		ls, lc := math.Sincos(.58 * speed)
		o.waves[j] = swell{math.Cos(a), math.Sin(a), k, speed, h, band.phase, ls, lc}
		steepness += k * h
	}
	o.chop = min(1.15, .93/steepness)
	// Power spacing concentrates samples around the camera. Keep the same
	// topology, buffer capacity and draw call throughout the flight.
	for i := range o.axis {
		x := float64(i-n) / float64(n)
		o.axis[i] = float32(x * (44 + .17*(float64(cfg.Radius)-44)*math.Pow(x, 6) + .83*(float64(cfg.Radius)-44)*math.Pow(x, 30)))
	}
	m := gfx.MeshData{Label: "ocean", Format: gfx.MeshPosNormalUVTangent, Vertices: make([]float32, width*width*12), Indices: make([]uint32, 0, 24*n*n)}
	for j, z := range o.axis {
		for i, x := range o.axis {
			k := j*width + i
			m.Vertices[k*12], m.Vertices[k*12+1], m.Vertices[k*12+2], m.Vertices[k*12+4] = x, 0, z, 1
			if i > 0 && j > 0 {
				a, b := uint32(k-width-1), uint32(k)
				m.Indices = append(m.Indices, a, b-1, b, a, b, a+1)
			}
		}
	}
	var err error
	o.mesh, err = r.createMesh(&m, false)
	if err != nil {
		return nil, err
	}
	if cfg.RayTracing && r.builtins && !r.cfg.DisableRayTracing {
		r.rt.registerStream(o.mesh, &m, &o.live, r)
	}
	o.detail, err = r.UploadTexture(oceanDetail())
	if err != nil {
		return nil, errors.Join(err, r.DestroyMesh(o.mesh))
	}
	o.mat, err = r.CreateMaterial(&gfx.MaterialDesc{
		Shader: oceanShader, Label: "ocean", NoCastShadows: true,
		Textures: gfx.MaterialTextures{Normal: o.detail},
		Params:   gfx.MaterialParams{BaseColor: mgl32.Vec4{float32(o.wind[0]), float32(o.wind[1]), min(cfg.Amplitude, 2), 1}},
	})
	if err != nil {
		return nil, errors.Join(err, r.DestroyMesh(o.mesh), r.DestroyTexture(o.detail))
	}
	return o, nil
}

func (o *Ocean) Append(p *gfx.FramePacket, f OceanFrame) error {
	if o.r == nil || o.r.closed {
		return gfx.ErrClosed
	}
	m, ok := o.r.meshes.Get(meshHandle(o.mesh))
	if !ok {
		return gfx.ErrInvalidHandle
	}
	if err := f.validate(); err != nil {
		return err
	}
	c := f.Center
	// Separate wave phase into X and Z components. The grid needs
	// only two sin/cos evaluations per axis sample per wave.
	for i, w := range o.waves {
		phase := math.Remainder(((float64(c[0])+f.Origin[0])*w.x+(float64(c[2])+f.Origin[1])*w.z)*w.k+w.phase-f.Seconds*w.speed, math.Pi*2)
		for col, x := range o.axis {
			a := &o.columns[col][i]
			a.sin, a.cos = math.Sincos(float64(x)*w.x*w.k + phase)
		}
	}
	// Preserve the last successful upload for readers if the next write
	// fails. A raster-only surface needs no separate published copy.
	if o.scratch == nil {
		o.scratch = o.data
		if o.r.autoGI.src.Meshes != nil || o.r.rt.streams[o.mesh] != nil {
			o.scratch = make([]byte, len(o.data))
		}
	}
	k := 0
	for _, z := range o.axis {
		var row [waveCount]wavePhase
		for i, w := range o.waves {
			row[i].sin, row[i].cos = math.Sincos(float64(z) * w.z * w.k)
		}
		for col, x := range o.axis {
			px, pz := c[0]+x, c[2]+z
			level := f.Surface(px, pz)
			depth := float32(60)
			if f.Bed != nil {
				depth = level - f.Bed(px, pz)
			}
			var y, dx, dz, sx, sz, xx, zz, xz, trail float64
			r2 := float64(x*x + z*z)
			amount := float64(min(1, max(.025, .14+depth*.53))) * max(0, 1-r2/110000)
			if amount > 0 {
				for i, w := range o.waves {
					a, b := o.columns[col][i], row[i]
					s, co := a.sin*b.cos+a.cos*b.sin, a.cos*b.cos-a.sin*b.sin
					h := w.height * amount * max(0, 1-r2*w.k*w.k/6300)
					y += h * s
					dx += w.x * h * co * o.chop
					dz += w.z * h * co * o.chop
					grad := h * w.k
					sx += w.x * grad * co
					sz += w.z * grad * co
					compression := grad * s * o.chop
					xx += compression * w.x * w.x
					zz += compression * w.z * w.z
					xz += compression * w.x * w.z
					trail += grad * (s*w.lagCos + co*w.lagSin) * o.chop
				}
			}
			// Compress troughs smoothly in shallow water. Keep the
			// derivative with the height so the normal flattens too.
			if y < 0 && depth < 12 {
				limit := max(.035, float64(depth)*.77)
				q := y / limit
				factor := 1 / math.Sqrt(1+q*q)
				y *= factor
				sx *= factor * factor * factor
				sz *= factor * factor * factor
			}
			if len(f.Wakes)+len(f.Channel) > 0 {
				y += float64(level - c[1])
				sx += float64((f.Surface(px+.05, pz) - f.Surface(px-.05, pz)) * 10)
				sz += float64((f.Surface(px, pz+.05) - f.Surface(px, pz-.05)) * 10)
				depth -= level - c[1]
			}
			// Cross the displaced surface tangents. Their XZ determinant
			// measures local compression, including intersecting crests.
			det := (1-xx)*(1-zz) - xz*xz
			nx, nz := -(1-zz)*sx-xz*sz, -(1-xx)*sz-xz*sx
			v := [12]float32{x + float32(dx), float32(y), z + float32(dz), float32(nx), float32(det), float32(nz), depth, float32(1 - det), float32(trail), x, z, 1}
			putFloats(o.scratch[k:], v[:])
			k += meshVertexStride
		}
	}
	if err := o.r.dev.WriteBuffer(m.vbuf, 0, o.scratch); err != nil {
		return err
	}
	o.data, o.scratch = o.scratch, o.data
	o.live.data = o.data
	o.live.publish(o.r, o.mesh, m.vbuf, true)
	// Project the absolute centre in double precision. The detail layers
	// repeat every 256 metres and seconds, keeping fragment UVs small.
	cx, cz := float64(c[0])+f.Origin[0], float64(c[2])+f.Origin[1]
	wrap := func(v float64) float32 { return float32(math.Remainder(v, 256)) }
	color := mgl32.Vec4{wrap(cx*o.wind[0] + cz*o.wind[1]), wrap(cz*o.wind[0] - cx*o.wind[1]), wrap(f.Seconds), 1}
	p.Instances = append(p.Instances, gfx.Instance{Mesh: o.mesh, Material: o.mat, Transform: mgl32.Translate3D(c[0], c[1], c[2]), Color: color})
	return nil
}

func (o *Ocean) Close() error {
	if o.r == nil || o.r.closed {
		return nil
	}
	r := o.r
	o.r = nil
	return errors.Join(r.DestroyMesh(o.mesh), r.DestroyMaterial(o.mat), r.DestroyTexture(o.detail))
}
