package scenerender

import (
	"image"

	"github.com/trogonengine/core/contracts/assets"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render"
	"github.com/trogonengine/render/geometrypages"
	"github.com/trogonengine/render/virtualtexture"
)

type streamedMesh struct {
	stream    *geometrypages.Stream
	packet    gfx.FramePacket
	instances []gfx.Instance
}
type streamedColor struct {
	binding *virtualtexture.Binding
	cache   *virtualtexture.Cache
	guid    assets.GUID
	rev     uint32
	extent  int
	region  image.Rectangle
}

func (p *Plugin) refreshPolicy() bool {
	r, ok := p.r.(*render.Renderer)
	if !ok {
		return false
	}
	_, geo, vt := r.GraphicsFeatures()
	changed := geo != p.geometry || vt != p.virtual
	if geo != p.geometry {
		for _, e := range p.meshes {
			e.rev = 0
		}
		p.geometry = geo
	}
	if vt != p.virtual {
		for _, e := range p.materials {
			e.rev, e.fallback = 0, 0
		}
		p.virtual = vt
	}
	return changed
}

func (p *Plugin) pageMesh(data *gfx.MeshData) *streamedMesh {
	if !p.geometry || len(data.Indices) < 2048*3 || len(data.Submeshes) > 1 || len(data.Morphs)+len(data.Skin) > 0 {
		return nil
	}
	h, err := geometrypages.Partition(data, 64<<10, nil)
	if err != nil || len(h.Pages) == h.Roots {
		return nil
	}
	// Captures may retain page handles when another world is drawn. Keep
	// selected pages until the asset is swept and limit transfers per draw.
	s, err := geometrypages.New(p.r.(*render.Renderer), h.Config(len(h.Pages), 1.5))
	if err != nil {
		return nil
	}
	return &streamedMesh{stream: s}
}

func (p *Plugin) queueMesh(s *streamedMesh, in gfx.Instance) {
	if len(s.instances) == 0 {
		p.streams = append(p.streams, s)
	}
	s.instances = append(s.instances, in)
	for _, v := range p.packet.Views {
		if v.Width == 0 || v.Height == 0 || v.Proj[11] != -1 || v.Proj[10] != 0 || v.Proj[14] <= 0 || v.Proj[0] <= 0 || v.Proj[5] <= 0 {
			continue
		}
		v.View = v.View.Mul4(in.Transform)
		s.packet.Views = append(s.packet.Views, v)
	}
}

func (p *Plugin) flushMeshes() {
	for _, s := range p.streams {
		var st geometrypages.Stats
		var err error
		if len(s.packet.Views) == 0 {
			st, err = s.stream.AppendFullDetail(&s.packet, 256<<10)
		} else {
			st, err = s.stream.Append(&s.packet, 256<<10)
		}
		if err != nil {
			p.log.Warn("scenerender: streaming mesh", "err", err)
		}
		if st.Pending > 0 {
			p.pending++
			p.streaming = true
		}
		for _, in := range s.instances {
			for _, page := range s.packet.Instances {
				in.Mesh = page.Mesh
				p.packet.Instances = append(p.packet.Instances, in)
			}
		}
		s.packet.Views = s.packet.Views[:0]
		s.packet.Instances = s.packet.Instances[:0]
		s.instances = s.instances[:0]
	}
	clear(p.streams)
	p.streams = p.streams[:0]
}

func (p *Plugin) freeMesh(e *meshEntry) {
	if e.stream != nil {
		_ = e.stream.stream.Close()
		e.stream = nil
	}
	if e.id != 0 {
		_ = p.r.DestroyMesh(e.id)
	}
}
func (p *Plugin) freeMaterial(e *materialEntry) {
	if e.pages != nil {
		_ = e.pages.binding.Close()
		e.pages = nil
	} else if e.id != 0 {
		_ = p.r.DestroyMaterial(e.id)
	}
}

func (p *Plugin) virtualBase(m *assets.Material) (gfx.TextureData, uint32) {
	// Pages are chosen and sampled by UV set 0, so a base colour on the
	// second set stays a regular texture.
	g := m.Textures[assets.SlotBaseColor].Texture
	if !p.virtual || g.IsZero() || m.Shader != assets.ShaderPBR || m.AlphaMode != assets.AlphaOpaque || !m.Textures[assets.SlotMetallicRoughness].Texture.IsZero() || m.Textures[assets.SlotBaseColor].TexCoord != 0 {
		return gfx.TextureData{}, 0
	}
	e := p.requestTexture(g)
	if e.h != 0 && p.reg.Status(e.h).State == assets.StateReady {
		if t, ok := p.reg.Texture(e.h); ok {
			d := t.TextureData()
			if d.Width == d.Height && d.Width >= 1024 && d.Width&(d.Width-1) == 0 && d.Format.IsSRGB() {
				return d, p.reg.Status(e.h).Revision
			}
		}
	}
	return gfx.TextureData{}, 0
}

func (p *Plugin) bindColor(g assets.GUID, data *gfx.TextureData, rev uint32) (*streamedColor, error) {
	r := p.r.(*render.Renderer)
	if err := r.RegisterVirtualTextures(); err != nil {
		return nil, err
	}
	// Keep small sources below the cost of an ordinary upload, including
	// on devices that sample compressed blocks directly.
	side := min(9, int(data.Width)/256)
	if data.Format == gfx.FormatBC1RGBAUnormSRGB {
		side = min(side, int(data.Width)/384)
	}
	c, err := virtualtexture.FromRepeatingTexture(data, 128, side)
	if err != nil {
		return nil, err
	}
	b, err := c.BindPBR(r, p.desc)
	if err != nil {
		return nil, err
	}
	return &streamedColor{b, c, g, rev, int(data.Width), image.Rectangle{}}, nil
}

// Resolve once per material after all instances and views have contributed.
// A frame with no visible triangles leaves the previous residency intact.
func (p *Plugin) flushColors() {
	if !p.virtual {
		return
	}
	for _, e := range p.materials {
		s := e.pages
		if s == nil || s.region.Empty() {
			continue
		}
		region := s.region
		s.region = image.Rectangle{}
		if e.retry.wait(e.rev) {
			continue
		}
		st, err := s.cache.Update(region, 0, 4)
		if err == nil {
			err = s.binding.Sync()
		}
		if err != nil {
			if e.retry.fail() {
				p.log.Warn("scenerender: paging texture", "err", err)
			}
			// Rebuild as an ordinary material on the next refresh.
			e.fallback = s.rev
		} else {
			e.retry = uploadRetry{}
		}
		if err != nil || st.Pending > 0 {
			p.pending++
			p.streaming = true
		}
	}
}
