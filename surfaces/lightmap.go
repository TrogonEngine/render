package surfaces

import (
	"fmt"
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

type vec = mgl32.Vec3
type uv = mgl32.Vec2

// Metrics describes a UV set in mesh space, assuming world units are metres.
type Metrics struct {
	Triangles, Degenerate, CollapsedUV, InvertedUV, Outside, InvalidNormals int
	TexelsPerMetre                                                          float64
}

func corners(m *gfx.MeshData, second bool, visit func([3]vec, [3]vec, [3]uv) error) error {
	if m == nil || m.Format != gfx.MeshPosNormalUVTangent && m.Format != gfx.MeshPosNormalUVTangentUV1Color || second && m.Format != gfx.MeshPosNormalUVTangentUV1Color {
		return fmt.Errorf("missing requested UV set")
	}
	stride := m.Format.Floats()
	if len(m.Vertices)%stride != 0 || len(m.Indices) == 0 || len(m.Indices)%3 != 0 {
		return fmt.Errorf("invalid indexed triangle mesh")
	}
	offset := 6
	if second {
		offset = 12
	}
	for i := 0; i < len(m.Indices); i += 3 {
		var p, n [3]vec
		var t [3]uv
		for k := range 3 {
			id := m.Indices[i+k]
			if uint64(id) >= uint64(len(m.Vertices)/stride) {
				return fmt.Errorf("vertex %d out of bounds", id)
			}
			v := m.Vertices[int(id)*stride:]
			p[k], n[k], t[k] = vec(v[:3]), vec(v[3:6]), uv(v[offset:offset+2])
			if !(p[k].LenSqr() < 1e24 && n[k].LenSqr() < 1e16 && t[k].LenSqr() < 1e16) {
				return fmt.Errorf("invalid vertex %d", id)
			}
		}
		if err := visit(p, n, t); err != nil {
			return err
		}
	}
	return nil
}
func cross(a, b uv) float32 { return a[0]*b[1] - a[1]*b[0] }

func Inspect(m *gfx.MeshData, second bool, width, height int) (Metrics, error) {
	var stats Metrics
	if width <= 0 || height <= 0 {
		return stats, fmt.Errorf("invalid texture size")
	}
	var world, tex float64
	err := corners(m, second, func(p, n [3]vec, t [3]uv) error {
		stats.Triangles++
		area := p[1].Sub(p[0]).Cross(p[2].Sub(p[0])).Len()
		if area < 1e-10 {
			stats.Degenerate++
			return nil
		}
		a := cross(t[1].Sub(t[0]), t[2].Sub(t[0]))
		if math.Abs(float64(a)) < 1e-10 {
			stats.CollapsedUV++
		}
		if a < 0 {
			stats.InvertedUV++
		}
		for _, v := range n {
			if math.Abs(float64(v.LenSqr())-1) > .02 {
				stats.InvalidNormals++
				break
			}
		}
		for _, v := range t {
			if min(v[0], v[1]) < 0 || max(v[0], v[1]) > 1 {
				stats.Outside++
				break
			}
		}
		world += float64(area)
		tex += math.Abs(float64(a)) * float64(width) * float64(height)
		return nil
	})
	if world > 0 {
		stats.TexelsPerMetre = math.Sqrt(tex / world)
	}
	return stats, err
}

// Irradiance returns baked diffuse radiance and its dominant direction
// towards the light. Supply a shadow test or probe lookup in this callback.
type Irradiance func(position, normal vec) (radiance, direction vec)
type Lightmap struct{ Energy, Direction gfx.TextureData }

// BakeLightmap rasterizes non-overlapping UV1 charts into a linear RGBM
// atlas (peak 8), plus a signed directional response for normal mapping.
func BakeLightmap(m *gfx.MeshData, size int, shade Irradiance) (Lightmap, error) {
	var out Lightmap
	if size < 4 || size > 4096 || shade == nil {
		return out, fmt.Errorf("invalid bake size or sampler")
	}
	stats, err := Inspect(m, true, size, size)
	if err != nil {
		return out, err
	}
	if stats.Degenerate+stats.CollapsedUV+stats.Outside+stats.InvalidNormals > 0 {
		return out, fmt.Errorf("invalid lightmap geometry: %+v", stats)
	}
	makeMap := func(label string) gfx.TextureData {
		return gfx.TextureData{Label: label, Format: gfx.FormatRGBA8Unorm, Width: uint32(size), Height: uint32(size), Mips: [][]byte{make([]byte, size*size*4)}}
	}
	out.Energy, out.Direction = makeMap("lightmap energy"), makeMap("lightmap direction")
	rgb, dirs := out.Energy.Mips[0], out.Direction.Mips[0]
	err = corners(m, true, func(p, n [3]vec, t [3]uv) error {
		for i := range t {
			t[i] = t[i].Mul(float32(size))
		}
		a, b := t[1].Sub(t[0]), t[2].Sub(t[0])
		det := cross(a, b)
		for y := int(min(t[0][1], t[1][1], t[2][1])); float32(y) < max(t[0][1], t[1][1], t[2][1]); y++ {
			for x := int(min(t[0][0], t[1][0], t[2][0])); float32(x) < max(t[0][0], t[1][0], t[2][0]); x++ {
				q := uv{float32(x) + .5, float32(y) + .5}.Sub(t[0])
				u, v := cross(q, b)/det, cross(a, q)/det
				w := 1 - u - v
				if min(u, v, w) < -1e-6 {
					continue
				}
				j := 4 * (y*size + x)
				if dirs[j+3] != 0 {
					if min(u, v, w) > 1e-5 {
						return fmt.Errorf("lightmap overlap at %d,%d", x, y)
					}
					continue
				}
				blend := func(r [3]vec) vec { return r[0].Mul(w).Add(r[1].Mul(u)).Add(r[2].Mul(v)) }
				norm := blend(n)
				if norm.LenSqr() < 1e-8 {
					return fmt.Errorf("ambiguous normal at %d,%d", x, y)
				}
				energy, dir := shade(blend(p), norm.Normalize())
				if !(energy.LenSqr() < 1e20 && dir.LenSqr() < 1e20) {
					return fmt.Errorf("nonfinite light sample")
				}
				if dir.LenSqr() > 1 {
					dir = dir.Normalize()
				}
				gain := min(255., max(1., math.Ceil(float64(max(energy[0], energy[1], energy[2]))*255/8)))
				for k := range 3 {
					rgb[j+k] = byteOf(float64(energy[k]) * 255 / (8 * gain))
					dirs[j+k] = byteOf(.5 + .5*float64(dir[k]))
				}
				rgb[j+3] = byte(gain)
				dirs[j+3] = 255
			}
		}
		return nil
	})
	if err != nil {
		return Lightmap{}, err
	}
	// Extend chart boundaries into a one-texel gutter for bilinear reads.
	for i := range size * size {
		j := 4 * i
		if dirs[j+3] != 0 {
			continue
		}
		for _, off := range []int{-1, 1, -size, size} {
			k := i + off
			if k < 0 || k >= size*size || off == -1 && i%size == 0 || off == 1 && i%size == size-1 || dirs[4*k+3] != 255 {
				continue
			}
			copy(rgb[j:j+4], rgb[k*4:k*4+4])
			copy(dirs[j:j+3], dirs[k*4:k*4+3])
			dirs[j+3] = 1
			break
		}
	}
	return out, nil
}

// BindLightmap reserves the two indicated material slots for indirect light.
func BindLightmap(m *gfx.MaterialDesc, energy, direction gfx.TextureID) error {
	if m == nil || energy == 0 || direction == 0 || m.Textures.Emissive != 0 || m.Textures.Occlusion != 0 || m.Shader != "" {
		return fmt.Errorf("expected PBR material with free emissive and occlusion slots")
	}
	var graph gfx.SurfaceGraph
	if m.Surface != nil {
		graph = *m.Surface
	}
	graph.DirectionalLightmap = true
	if err := graph.Validate(); err != nil {
		return err
	}
	m.Surface = &graph
	m.Textures.Emissive, m.Textures.Occlusion = energy, direction
	m.Textures.UV1 |= gfx.TexEmissive | gfx.TexOcclusion
	return nil
}
