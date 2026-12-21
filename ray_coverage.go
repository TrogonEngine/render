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
	if len(pixels) == 0 {
		return
	}
	if r.rt.alpha == nil {
		r.rt.alpha = make(map[gfx.TextureID]rayAlpha)
	}
	r.rt.alpha[id] = rayAlpha{w, h, pixels}
}

type coverageKey struct {
	part      *rtPart
	texture   gfx.TextureID
	threshold float32
}

// The first word enables layered traversal. Each material header points
// to UVs in BLAS primitive order and a shared packed R8 alpha plane.
// Instance opacity stays in the instance buffer so fading and animated
// poses never force a texture upload.
type rayCoverage struct {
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
		if ok && (m.mask || m.blend) {
			key.threshold = max(0, m.cutoff)
			if m.blend {
				key.threshold = -1
			}
			key.texture = m.maps.BaseColorTex
			if _, ok := s.alpha[key.texture]; ok && len(s.meshes[in.Mesh].parts[in.Submesh].uv) > 0 {
				key.part = &s.meshes[in.Mesh].parts[in.Submesh]
			}
			if c.active == nil {
				c.active = make(map[coverageKey]uint32)
			}
			c.active[key] = c.headers[key]
			dirty = dirty || c.active[key] == 0
			s.inst[i].Offsets[2] = math.Float32bits(m.base[3] * in.Color[3])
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
		if err := r.rtEnsure(4, &c.buffer, "rt.coverage", uint64(len(c.data))); err != nil {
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
	size := uint64(4) + uint64(len(c.active))*20
	images := make(map[gfx.TextureID]uint32)
	coords := make(map[*rtPart]uint32)
	for k := range c.active {
		c.active[k] = 0
		if images[k.texture] == 0 {
			size += uint64(len(alpha[k.texture].pixels))
			images[k.texture] = 1
		}
		if k.part != nil && coords[k.part] == 0 {
			size += uint64(len(k.part.uv))
			coords[k.part] = 1
		}
	}
	if size > min(limit, uint64(math.MaxUint32), uint64(math.MaxInt)) {
		return false
	}
	clear(images)
	clear(coords)
	c.data = slices.Grow(c.data[:0], int(size))

	c.data = binary.LittleEndian.AppendUint32(c.data[:0], uint32(len(c.active)))

	for _, k := range c.keys {
		if off, ok := c.active[k]; !ok || off != 0 {
			continue
		}
		// Repack in draw order, once per distinct header.
		a := alpha[k.texture]
		if k.part != nil && coords[k.part] == 0 {
			coords[k.part] = uint32(len(c.data) / 4)
			c.data = append(c.data, k.part.uv...)
		}
		if len(a.pixels) != 0 && images[k.texture] == 0 {
			images[k.texture] = uint32(len(c.data) / 4)
			c.data = append(c.data, a.pixels...)
		}
		c.active[k] = uint32(len(c.data) / 4)
		for _, v := range [...]uint32{math.Float32bits(k.threshold), coords[k.part], images[k.texture], a.width, a.height} {
			c.data = binary.LittleEndian.AppendUint32(c.data, v)
		}
	}
	return true
}
