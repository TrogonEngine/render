package dynamicgi

import (
	"encoding/binary"
	"fmt"
	"math"
	"slices"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// Immutable source identities let animation reuse the packed texture and UV
// buffer. Constant diffuse materials need no table entry.
type textureSet struct {
	base, emission, metal          *gfx.TextureData
	metallic, roughness, coat, ior float32
	absorption                     mgl32.Vec3
	specular                       bool
}

func resolveTextures(src Sources, material gfx.MaterialID, d *gfx.MaterialDesc) (textureSet, error) {
	var set textureSet
	ids := [...]gfx.TextureID{d.Textures.BaseColor, d.Textures.Emissive, d.Textures.MetallicRoughness}
	for i, dst := range [...]**gfx.TextureData{&set.base, &set.emission, &set.metal} {
		if id := ids[i]; id != 0 {
			*dst = src.Textures[id]
			if *dst == nil {
				return set, fmt.Errorf("missing texture %d", id)
			}
		}
	}
	if src.Specular {
		p := d.Params
		if !(p.Roughness >= 0 && p.Roughness <= 1 && p.Clearcoat >= 0 && p.Clearcoat <= 1) ||
			p.GlassIOR != 0 && (d.Alpha != gfx.AlphaBlend || !(p.GlassIOR >= 1 && p.GlassIOR <= 3)) {
			return set, fmt.Errorf("invalid roughness, clearcoat or glass IOR")
		}
		set.absorption = p.Absorption
		if override, ok := src.Absorption[material]; ok {
			set.absorption = override
		}
		if !p.ValidSurface() || !nonnegative(set.absorption) || (p.GlassIOR == 0 && set.absorption != (mgl32.Vec3{})) {
			return set, fmt.Errorf("expected nonnegative, finite absorption on a glass material")
		}
		set.specular = true
		set.roughness, set.coat, set.ior = p.Roughness, p.Clearcoat, p.GlassIOR
	}
	if set.metal != nil || set.specular {
		set.metallic = d.Params.Metallic
		if !finite(set.metallic) || set.metallic < 0 || set.metallic > 1 {
			return set, fmt.Errorf("invalid metallic factor")
		}
	}
	return set, nil
}

// All addresses are word offsets. Zero selects the default white sample or
// the default UV (0,0). The first 256 words decode sRGB before filtering.
type textureTable []uint32

const maxTableWords = min(math.MaxInt, math.MaxUint32) / 4

func (t *textureTable) addTexture(data *gfx.TextureData) (uint32, error) {
	w, h := data.Width, data.Height
	if w == 0 || h == 0 || len(data.Mips) == 0 || uint64(w)*uint64(h) > math.MaxUint32/4 || uint64(len(data.Mips[0])) != uint64(w)*uint64(h)*4 {
		return 0, fmt.Errorf("invalid texture level %dx%d", w, h)
	}
	var bgra bool
	switch data.Format {
	case gfx.FormatRGBA8Unorm, gfx.FormatRGBA8UnormSRGB:
	case gfx.FormatBGRA8Unorm, gfx.FormatBGRA8UnormSRGB:
		bgra = true
	default:
		return 0, fmt.Errorf("expected an RGBA8 or BGRA8 texture, got %v", data.Format)
	}
	if uint64(len(*t))+3+uint64(w)*uint64(h) > maxTableWords {
		return 0, fmt.Errorf("texture table too large")
	}
	off := uint32(len(*t))
	var srgb uint32
	if data.Format.IsSRGB() {
		srgb = 1
	}
	*t = slices.Grow(*t, 3+len(data.Mips[0])/4)
	*t = append(*t, w, h, srgb)
	for b := data.Mips[0]; len(b) != 0; b = b[4:] {
		pixel := binary.LittleEndian.Uint32(b)
		if bgra {
			pixel = pixel&0xff00ff00 | (pixel&255)<<16 | (pixel>>16)&255
		}
		*t = append(*t, pixel)
	}
	return off, nil
}

func (t *textureTable) addUVs(m *gfx.MeshData, submesh uint32) (uint32, error) {
	// UV set 0, at the same place in both formats that have one.
	stride := m.Format.Floats()
	if m.Format != gfx.MeshPosNormalUVTangent && m.Format != gfx.MeshPosNormalUVTangentUV1Color {
		return 0, nil
	}
	indices, err := meshIndices(m, submesh)
	if err != nil {
		return 0, err
	}
	if uint64(len(*t))+2*uint64(len(indices)) > maxTableWords {
		return 0, fmt.Errorf("texture table too large")
	}
	off := uint32(len(*t))
	*t = slices.Grow(*t, 2*len(indices))
	for _, i := range indices {
		if uint64(i) >= uint64(len(m.Vertices)/stride) {
			return 0, fmt.Errorf("invalid UV index")
		}
		j := int(i)*stride + 6
		u, v := m.Vertices[j], m.Vertices[j+1]
		if !finite(u) || !finite(v) {
			return 0, fmt.Errorf("invalid UV coordinates")
		}
		*t = append(*t, math.Float32bits(u), math.Float32bits(v))
	}
	return off, nil
}

func packTextures(parts []part) (textureTable, error) {
	type meshPart struct {
		mesh    *gfx.MeshData
		submesh uint32
	}
	var table textureTable
	images := make(map[*gfx.TextureData]uint32)
	sets := make(map[textureSet]uint32)
	coords := make(map[meshPart]uint32)
	for i := range parts {
		p := &parts[i]
		if p.maps == (textureSet{}) {
			continue
		}
		if table == nil {
			table = make(textureTable, 256)
			for j := range table {
				x := float64(j) / 255
				linear := x / 12.92
				if x > .04045 {
					linear = math.Pow((x+.055)/1.055, 2.4)
				}
				table[j] = math.Float32bits(float32(linear))
			}
		}
		if sets[p.maps] == 0 {
			for _, image := range [...]*gfx.TextureData{p.maps.base, p.maps.emission, p.maps.metal} {
				if image != nil && images[image] == 0 {
					off, err := table.addTexture(image)
					if err != nil {
						return nil, fmt.Errorf("instance %d: %w", i, err)
					}
					images[image] = off
				}
			}
			if len(table) > maxTableWords-10 {
				return nil, fmt.Errorf("texture table too large")
			}
			sets[p.maps] = uint32(len(table))
			rough := float32(-1) // diffuse-only material
			if p.maps.specular {
				rough = p.maps.roughness
			}
			table = append(table, images[p.maps.base], images[p.maps.emission], images[p.maps.metal],
				math.Float32bits(p.maps.metallic), math.Float32bits(rough), math.Float32bits(p.maps.coat), math.Float32bits(p.maps.ior))
			for _, coefficient := range p.maps.absorption {
				table = append(table, math.Float32bits(coefficient))
			}
		}
		p.material = sets[p.maps]
		if p.maps.base == nil && p.maps.emission == nil && p.maps.metal == nil {
			p.uv = 0
			continue
		}
		key := meshPart{p.mesh, p.Submesh}
		if _, ok := coords[key]; !ok {
			off, err := table.addUVs(p.mesh, p.Submesh)
			if err != nil {
				return nil, fmt.Errorf("instance %d: %w", i, err)
			}
			coords[key] = off
		}
		p.uv = coords[key]
	}
	return table, nil
}

func (t textureTable) coords(off uint32, u, v float32) (float32, float32) {
	if off == 0 {
		return 0, 0
	}
	f := func(i uint32) float32 { return math.Float32frombits(t[off+i]) }
	interp := func(i uint32) float32 { return (1-u-v)*f(i) + u*f(i+2) + v*f(i+4) }
	return interp(0), interp(1)
}

func (t textureTable) sample(off uint32, u, v float32) mgl32.Vec4 {
	if off == 0 {
		return mgl32.Vec4{1, 1, 1, 1}
	}
	w, h := t[off], t[off+1]
	texel := func(x, y uint32) mgl32.Vec4 {
		p := t[off+3+y*w+x]
		c := mgl32.Vec4{float32(p & 255), float32(p >> 8 & 255), float32(p >> 16 & 255), float32(p >> 24)}.Mul(1.0 / 255)
		if t[off+2] != 0 {
			for i := range 3 {
				c[i] = math.Float32frombits(t[(p>>(i*8))&255])
			}
		}
		return c
	}
	axis := func(x float32, size uint32) (uint32, uint32, float32) {
		at := (x-float32(math.Floor(float64(x))))*float32(size) - .5
		left := float32(math.Floor(float64(at)))
		a := uint32((int64(left) + int64(size)) % int64(size))
		return a, (a + 1) % size, at - left
	}
	x, x1, fx := axis(u, w)
	y, y1, fy := axis(v, h)
	row := func(j uint32) mgl32.Vec4 { return texel(x, j).Mul(1 - fx).Add(texel(x1, j).Mul(fx)) }
	return row(y).Mul(1 - fy).Add(row(y1).Mul(fy))
}
