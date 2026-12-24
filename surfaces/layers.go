package surfaces

import (
	"errors"
	"math"
	"slices"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// Layer blends another finish over a base set. Mask is one byte per texel.
// HeightBias weights the difference between the two relief maps. Transition
// is the width of the soft edge in mask units (0..1).
type Layer struct {
	Finish                 Set
	Mask                   []byte
	HeightBias, Transition float32
}

func validMap(t gfx.TextureData, n int, format gfx.TextureFormat) bool {
	return n > 0 && n <= 16384 && t.Width == uint32(n) && t.Height == uint32(n) && t.Format == format && len(t.Mips) > 0 && len(t.Mips[0]) == n*n*4
}

func (s Set) valid(n int) bool {
	return validMap(s.Color, n, gfx.FormatRGBA8UnormSRGB) && validMap(s.Packed, n, gfx.FormatRGBA8Unorm) && validMap(s.Normal, n, gfx.FormatRGBA8Unorm)
}

// Blend bakes a height-aware stack in order. Colour blends in linear light,
// roughness in squared roughness and tangent normals on the unit sphere.
func (s Set) Blend(layers ...Layer) (Set, error) {
	n := int(s.Color.Width)
	if !s.valid(n) {
		return Set{}, errors.New("surfaces: invalid base set")
	}
	for _, l := range layers {
		if !l.Finish.valid(n) || len(l.Mask) != n*n || !(l.HeightBias >= 0 && l.HeightBias <= 1 && l.Transition > 0 && l.Transition <= 1) {
			return Set{}, errors.New("surfaces: invalid layer")
		}
	}
	color, packed, norm := slices.Clone(s.Color.Mips[0]), slices.Clone(s.Packed.Mips[0]), slices.Clone(s.Normal.Mips[0])
	var linear [256]float64
	for i := range linear {
		c := float64(i) / 255
		linear[i] = c / 12.92
		if c > .04045 {
			linear[i] = math.Pow((c+.055)/1.055, 2.4)
		}
	}
	for _, l := range layers {
		c, p, b := l.Finish.Color.Mips[0], l.Finish.Packed.Mips[0], l.Finish.Normal.Mips[0]
		for i, mask := range l.Mask {
			j := 4 * i
			m := float64(mask) / 255
			// The height term vanishes at both ends of the painted mask.
			m += 4 * m * (1 - m) * float64(l.HeightBias) * (float64(p[j]) - float64(packed[j])) / 255
			w := smooth(.5 + (m-.5)/float64(l.Transition))
			if w == 0 {
				continue
			}
			if w == 1 {
				copy(color[j:j+4], c[j:j+4])
				copy(packed[j:j+4], p[j:j+4])
				copy(norm[j:j+4], b[j:j+4])
				continue
			}
			mix := func(a, b float64) float64 { return a + (b-a)*w }
			var normal mgl32.Vec3
			for k := range 4 {
				h := j + k
				v := mix(float64(packed[h]), float64(p[h]))
				if k == 1 {
					v = math.Sqrt(mix(float64(packed[h])*float64(packed[h]), float64(p[h])*float64(p[h])))
				}
				packed[h] = byte(v + .5)
				if k == 3 {
					color[h] = byte(mix(float64(color[h]), float64(c[h])) + .5)
					norm[h] = byte(mix(float64(norm[h]), float64(b[h])) + .5)
					continue
				}
				v = mix(linear[color[h]], linear[c[h]])
				if v <= .0031308 {
					v *= 12.92
				} else {
					v = 1.055*math.Pow(v, 1/2.4) - .055
				}
				color[h] = byteOf(v)
				normal[k] = float32(mix(float64(norm[h]), float64(b[h])) - 127.5)
			}
			if normal.LenSqr() < 1e-6 {
				normal = mgl32.Vec3{0, 0, 1}
			}
			for k, v := range normal.Normalize() {
				norm[j+k] = byteOf(.5 + .5*float64(v))
			}
		}
	}
	out := Set{squareTexture("layers.colour", n, color, true), squareTexture("layers.packed", n, packed, false), squareTexture("layers.normal", n, norm, false)}
	out.foldSlopes()
	return out, nil
}

// Displace moves a rigid indexed mesh along its normals by (height-mid)*scale
// metres. Uses repeating UV0 and the red channel of the packed map. Upload
// the returned geometry for consistent silhouettes in depth and ray passes.
func (s Set) Displace(src gfx.MeshData, scale, mid float32) (gfx.MeshData, error) {
	n := int(s.Packed.Width)
	stride := src.Format.Floats()
	invalid := errors.New("surfaces: displacement needs a valid packed map and rigid UV triangles without LODs or meshlets")
	if !validMap(s.Packed, n, gfx.FormatRGBA8Unorm) || !(mid >= 0 && mid <= 1 && math.Abs(float64(scale)) < 1e6) ||
		(stride != 12 && stride != 18) || len(src.Skin)+len(src.Morphs)+len(src.Meshlets)+len(src.LODs) != 0 || len(src.Indices) == 0 || len(src.Indices)%3 != 0 || len(src.Vertices)%stride != 0 {
		return gfx.MeshData{}, invalid
	}
	v := slices.Clone(src.Vertices)
	normals := make([]mgl32.Vec3, len(v)/stride)
	for i := range normals {
		a := v[i*stride:]
		for _, f := range a[:stride] {
			if !(math.Abs(float64(f)) < 1e9) {
				return gfx.MeshData{}, invalid
			}
		}
		normal := mgl32.Vec3(a[3:6])
		if normal.LenSqr() < 1e-12 {
			return gfx.MeshData{}, invalid
		}
		x, y := fract(float64(a[6]))*float64(n)-.5, fract(float64(a[7]))*float64(n)-.5
		u, w := fract(x), fract(y)
		sample := func(dx, dy int) float64 {
			col, row := (int(math.Floor(x))+dx+n)%n, (int(math.Floor(y))+dy+n)%n
			return float64(s.Packed.Mips[0][4*(row*n+col)]) / 255
		}
		height := (1-w)*((1-u)*sample(0, 0)+u*sample(1, 0)) + w*((1-u)*sample(0, 1)+u*sample(1, 1))
		pos := mgl32.Vec3(a[:3]).Add(normal.Normalize().Mul((float32(height) - mid) * scale))
		copy(a, pos[:])
	}
	for i := 0; i < len(src.Indices); i += 3 {
		tri := src.Indices[i : i+3]
		var p [3]mgl32.Vec3
		for j, k := range tri {
			if uint64(k) >= uint64(len(normals)) {
				return gfx.MeshData{}, invalid
			}
			p[j] = mgl32.Vec3(v[int(k)*stride:][:3])
		}
		face := p[1].Sub(p[0]).Cross(p[2].Sub(p[0]))
		for _, k := range tri {
			normals[k] = normals[k].Add(face)
		}
	}
	for i, normal := range normals {
		if normal.LenSqr() < 1e-18 {
			continue
		}
		normal = normal.Normalize()
		a := v[i*stride:]
		tangent := mgl32.Vec3(a[8:11])
		tangent = tangent.Sub(normal.Mul(normal.Dot(tangent)))
		if tangent.LenSqr() < 1e-10 {
			axis := mgl32.Vec3{1, 0, 0}
			if mgl32.Abs(normal[0]) > .9 {
				axis = mgl32.Vec3{0, 1, 0}
			}
			tangent = normal.Cross(axis)
		}
		tangent = tangent.Normalize()
		copy(a[3:6], normal[:])
		copy(a[8:11], tangent[:])
	}
	src.Vertices = v
	return src, nil
}
