package scenerender

import (
	"image"
	"time"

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
	uv1     bool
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
	r := p.r.(*render.Renderer)
	cfg := h.Config(len(h.Pages), 1.5)
	cfg.GPURequests = r.Caps().Backend == gfx.BackendVulkan
	cfg.UploadTime = 2 * time.Millisecond
	s, err := geometrypages.New(r, cfg)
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
	if len(s.instances) > 1 {
		return
	}
	for _, v := range p.packet.Views {
		if v.Width == 0 || v.Height == 0 || v.Proj[11] != -1 || v.Proj[10] != 0 || v.Proj[14] <= 0 || v.Proj[0] <= 0 || v.Proj[5] <= 0 {
			continue
		}
		s.packet.Views = append(s.packet.Views, v)
	}
}

func (p *Plugin) flushMeshes() {
	var pages render.Residency
	if r, ok := p.r.(*render.Renderer); ok && len(p.streams) > 0 {
		if finish := r.BeginStreamingProfile("Geometry streaming"); finish != nil {
			defer func() { finish(pages) }()
		}
	}
	for _, s := range p.streams {
		var st geometrypages.Stats
		var err error
		if len(s.packet.Views) == 0 {
			st, err = s.stream.AppendFullInstances(&s.packet, s.instances, 256<<10)
		} else {
			st, err = s.stream.AppendInstances(&s.packet, s.instances, 256<<10)
		}
		if err != nil {
			p.log.Warn("scenerender: streaming mesh", "err", err)
		}
		pages.Pending += st.Pending
		pages.Evicted += st.Evicted
		pages.Resident += st.Resident
		pages.Denied += st.Denied
		if st.Pending > 0 || st.FeedbackPending {
			p.pending++
			p.streaming = true
		}
		for _, in := range s.packet.Instances {
			p.appendInstance(in)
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
	g := m.Textures[assets.SlotBaseColor].Texture
	if !p.virtual || g.IsZero() || m.Shader != assets.ShaderPBR || m.AlphaMode != assets.AlphaOpaque || !m.Textures[assets.SlotMetallicRoughness].Texture.IsZero() {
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
	// Reserve the atlas and page table as a pair. A smaller atlas
	// coarsens the desired mip while keeping the root available.
	free := r.StreamingHeadroom()
	for side > 2 && atlasBytes(side, int(data.Width)/128) > free {
		side--
	}
	if atlasBytes(side, int(data.Width)/128) > free {
		return nil, virtualtexture.ErrAtlasBudget
	}
	c, err := virtualtexture.FromRepeatingTexture(data, 128, side)
	if err != nil {
		return nil, err
	}
	b, err := c.BindPBR(r, p.desc)
	if err != nil {
		return nil, err
	}
	return &streamedColor{binding: b, cache: c, guid: g, rev: rev, extent: int(data.Width), uv1: p.desc.Textures.UV1&gfx.TexBaseColor != 0}, nil
}

// Resolve once per material after all instances and views have contributed.
// A frame with no visible triangles leaves the previous residency intact.
func (p *Plugin) flushColors() {
	var pages render.Residency
	if r, ok := p.r.(*render.Renderer); ok && p.virtual {
		if finish := r.BeginStreamingProfile("Texture streaming"); finish != nil {
			defer func() { finish(pages) }()
		}
	}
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
		pages.Pending += st.Pending
		pages.Evicted += st.Evicted
		pages.Resident += st.Resident
		if err != nil || st.Pending > 0 {
			p.pending++
			p.streaming = true
		}
	}
}

func atlasBytes(side, tiles int) uint64 {
	width := uint64(side) * 130
	return 4 * (width*width + uint64(tiles)*uint64(tiles))
}
