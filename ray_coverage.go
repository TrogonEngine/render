package render

import (
	"encoding/binary"
	"math"
	"slices"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/bc"
)

// Keep only nontrivial alpha, independent of the lifetime of upload data.
type rayAlpha struct {
	width, height uint32
	pixels        []byte
}

func (r *Renderer) rememberAlpha(id gfx.TextureID, f gfx.TextureFormat, w, h uint32, src []byte) {
	if r.cfg.DisableRayTracing {
		return
	}
	var pixels []byte
	switch f {
	case gfx.FormatRGBA8Unorm, gfx.FormatRGBA8UnormSRGB, gfx.FormatBGRA8Unorm, gfx.FormatBGRA8UnormSRGB:
		for i := 3; i < len(src); i += 4 {
			if src[i] == 255 {
				continue
			}
			pixels = make([]byte, (len(src)/4+3)&^3)
			for j := 0; j < len(src)/4; j++ {
				pixels[j] = src[j*4+3]
			}
			break
		}
	case gfx.FormatBC1RGBAUnorm, gfx.FormatBC1RGBAUnormSRGB, gfx.FormatBC3RGBAUnorm, gfx.FormatBC3RGBAUnormSRGB, gfx.FormatBC7RGBAUnorm, gfx.FormatBC7RGBAUnormSRGB,
		gfx.FormatETC2RGBA8Unorm, gfx.FormatETC2RGBA8UnormSRGB, gfx.FormatASTC4x4Unorm, gfx.FormatASTC4x4UnormSRGB,
		gfx.FormatASTC6x6Unorm, gfx.FormatASTC6x6UnormSRGB, gfx.FormatASTC8x8Unorm, gfx.FormatASTC8x8UnormSRGB:
		var err error
		pixels, err = bc.AlphaPlane(f, w, h, src)
		if err != nil {
			r.log.Warn("render: ignoring unsupported ray alpha texture", "err", err)
			return
		}
	}
	r.setRayAlpha(id, w, h, pixels)
}

func (r *Renderer) setRayAlpha(id gfx.TextureID, w, h uint32, pixels []byte) {
	if len(pixels) == 0 {
		delete(r.rt.alpha, id)
		return
	}
	if r.rt.alpha == nil {
		r.rt.alpha = make(map[gfx.TextureID]rayAlpha)
	}
	r.rt.alpha[id] = rayAlpha{w, h, pixels}
}

// Glass follows the 12-word coverage header only for dielectrics. Keep
// the instance stride and storage binding count the same on every GPU.
type rayGlass struct {
	words  [7]float32
	packed bool
}

func newRayGlass(p gfx.MaterialParams) *rayGlass {
	thickness := p.Thickness
	if p.Optics.SolidGlass {
		thickness = -1 // use the actual distance between mesh intersections
	}
	return &rayGlass{words: [7]float32{p.GlassIOR, glassSpread(p), thickness, orOne(p.Optics.Transmission),
		p.Absorption[0], p.Absorption[1], p.Absorption[2]}, packed: p.Optics.PackedGlass}
}

type coverageKey struct {
	part       *rtPart
	glass      *rayGlass
	texture    gfx.TextureID
	threshold  float32
	maps       [5]gfx.TextureID // base, emission, metallic/roughness, normal, occlusion
	uv1        gfx.TextureSet
	root       gfx.BufferID
	clampBase  bool
	shadowless bool // only while traced light asks
}

// The first word enables layered traversal. Each material header points
// to UVs in BLAS primitive order and a shared packed R8 alpha plane.
// Instance opacity stays in the instance buffer so fading and animated
// poses never force a texture upload.
type rayCoverage struct {
	tiles   rayTiles
	warned  bool
	buffer  gfx.BufferID
	headers map[coverageKey]uint32
	active  map[coverageKey]uint32
	keys    []coverageKey
	data    []byte
}

func (r *Renderer) uploadCoverage(p *gfx.FramePacket) error {
	s := &r.rt
	c := &s.coverage
	clear(c.active)
	clear(c.keys)
	c.keys = c.keys[:0]
	dirty := c.buffer == 0
	for i, k := range s.tlas.order {
		in := &p.Instances[s.instOrder[k]]
		m, ok := r.material(in.Material)
		key := coverageKey{}
		if ok {
			part := &s.meshes[in.Mesh].parts[in.Submesh]
			if m.mask || m.blend {
				key.threshold = max(0, m.cutoff)
				if m.blend {
					key.threshold = -1
					key.glass = m.glass
				}
				key.texture = m.maps.BaseColorTex
				s.inst[i].Offsets[2] = math.Float32bits(m.base[3] * in.Color[3])
			}
			key.maps = [5]gfx.TextureID{m.rayMaps.BaseColor, m.rayMaps.Emissive, m.rayMaps.MetallicRoughness, m.rayMaps.Normal, m.rayMaps.Occlusion}
			if m.virtualBase {
				key.root, key.clampBase = m.uniform, m.clampBase
			}
			key.shadowless = m.shadowless && s.shadowless
			if len(part.extra) > 0 {
				key.uv1 = m.rayMaps.UV1
				key.part = part
			}
			if len(part.uv) > 0 && key.maps != ([5]gfx.TextureID{}) {
				key.part = part
			}
		}
		if key != (coverageKey{}) {
			if c.active == nil {
				c.active = make(map[coverageKey]uint32)
			}
			c.active[key] = c.headers[key]
			dirty = dirty || c.active[key] == 0
		}
		c.keys = append(c.keys, key)
	}
	if dirty || len(c.active) != len(c.headers) {
		if !c.pack(s.alpha, r.cullLimit()) {
			if !c.warned {
				r.log.Warn("render: ray coverage exceeds storage buffer limit, using rasterization")
				c.warned = true
			}
			s.on = false
			s.native.active = false
			return nil
		}
		c.tiles.prepare(uint64(len(c.data)), uint64(r.dev.Caps().Limits.MinStorageBufferOffsetAlignment), min(r.cullLimit(), uint64(math.MaxUint32)), c.keys, c.active, c.data)
		if err := r.rtEnsure(4, &c.buffer, "rt.coverage", c.tiles.end); err != nil {
			return err
		}
		if err := r.dev.WriteBuffer(c.buffer, 0, c.data); err != nil {
			return err
		}
		c.headers, c.active = c.active, c.headers
		clear(c.active)
	}
	for i, key := range c.keys {
		s.inst[i].Offsets[3] = c.headers[key]
	}
	return nil
}

func (c *rayCoverage) pack(alpha map[gfx.TextureID]rayAlpha, limit uint64) bool {
	// Preflight before allocating. Count each texture and UV stream once,
	// even when materials have different thresholds or share a submesh.
	size := uint64(4) + uint64(len(c.active))*48
	images := make(map[gfx.TextureID]uint32)
	coords := make(map[*rtPart]uint32)
	for k := range c.active {
		c.active[k] = 0
		if k.glass != nil {
			size += uint64(len(k.glass.words)) * 4
		}
		if images[k.texture] == 0 {
			size += uint64(len(alpha[k.texture].pixels))
			images[k.texture] = 1
		}
		if k.part != nil && coords[k.part] == 0 {
			size += uint64(len(k.part.uv)) + uint64(len(k.part.extra))
			coords[k.part] = 1
		}
	}
	if size > min(limit, uint64(math.MaxUint32), uint64(math.MaxInt)) {
		return false
	}
	clear(images)
	clear(coords)
	c.data = slices.Grow(c.data[:0], int(size))

	c.data = binary.LittleEndian.AppendUint32(c.data[:0], 0)

	for _, k := range c.keys {
		if off, ok := c.active[k]; !ok || off != 0 {
			continue
		}
		// Repack in draw order, once per distinct header.
		a := alpha[k.texture]
		if k.part != nil && coords[k.part] == 0 {
			coords[k.part] = uint32(len(c.data) / 4)
			c.data = append(c.data, k.part.uv...)
			c.data = append(c.data, k.part.extra...)
		}
		if len(a.pixels) != 0 && images[k.texture] == 0 {
			images[k.texture] = uint32(len(c.data) / 4)
			c.data = append(c.data, a.pixels...)
		}
		if k.texture != 0 || k.shadowless {
			putU32(c.data, 1)
		}
		var extra uint32
		if k.part != nil && len(k.part.extra) > 0 {
			extra = coords[k.part] + uint32(len(k.part.uv)/4)
		}
		c.active[k] = uint32(len(c.data) / 4)
		flags := uint32(k.uv1)
		if k.clampBase {
			flags |= 1 << 31
		}
		if k.shadowless {
			flags |= 1 << 28
		}
		if k.glass != nil {
			flags |= 1 << 30
			if k.glass.packed {
				flags |= 1 << 29
			}
		}
		for _, v := range [...]uint32{math.Float32bits(k.threshold), coords[k.part], images[k.texture], a.width, a.height, extra, flags, 0, 0, 0, 0, 0} {
			c.data = binary.LittleEndian.AppendUint32(c.data, v)
		}
		if k.glass != nil {
			for _, v := range k.glass.words {
				c.data = binary.LittleEndian.AppendUint32(c.data, math.Float32bits(v))
			}
		}
	}
	return true
}
