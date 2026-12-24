package render

import (
	"errors"
	"fmt"
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// The second directional light. It is lit by the variant of the extra
// lighting (light_extras.go) and shares the sun's split of the view into
// slices: only its projections are its own. Its maps are layers of the
// shadow atlas past the local lights', which the atlas grows by when a
// scene first has a moon with shadows.

// moonStart is the logical layer of its first cascade.
const moonStart = sunPageStart + 4*maxCascades

type moonShadows struct {
	layers uint32 // of the atlas that are the moon's
	failed bool
}

type moonTargets struct {
	cascades int
	uniform  []gfx.BufferID
	group    []gfx.BindGroupID
}

func moonLit(p *gfx.FramePacket) bool {
	return p.Moon.Direction.Len() > 0 && max(p.Moon.Color[0], p.Moon.Color[1], p.Moon.Color[2]) > 0
}

func (r *Renderer) moonShadows(p *gfx.FramePacket) bool {
	return r.builtins && !r.opts.noShadows && p.Moon.Shadows && moonLit(p)
}

// growMoon gives the atlas the moon's layers. The views are rebuilt around
// the new texture, as after a change of the scene settings.
func (r *Renderer) growMoon(p *gfx.FramePacket) error {
	m := &r.moon
	if m.layers != 0 || m.failed || !r.moonShadows(p) && !(r.strikes.armed && !r.opts.noShadows) {
		return nil
	}
	layers := r.shadowLayers() + uint32(r.cfg.Cascades)
	err := fmt.Errorf("the device allows %d layers of %d: %w", r.limits.MaxTextureArrayLayers, layers, gfx.ErrUnsupported)
	var atlas gfx.TextureID
	if uint64(layers) <= uint64(r.limits.MaxTextureArrayLayers) {
		atlas, err = r.createShadowAtlas(layers)
	}
	if err != nil {
		if errors.Is(err, gfx.ErrDeviceLost) {
			return err
		}
		m.failed = true
		r.log.Warn("render: the second directional light has no shadows", "err", err)
		return nil
	}
	r.Defer(r.shared.shadowMap.Resource())
	r.shared.shadowMap = atlas
	m.layers = uint32(r.cfg.Cascades)
	for i := range r.views {
		r.freeTargets(&r.views[i], false)
	}
	r.views = r.views[:0]
	r.virtual = virtualShadow{}
	r.shadowCache.invalidate()
	return r.remakeLitGroups()
}

func (r *Renderer) createShadowAtlas(layers uint32) (gfx.TextureID, error) {
	return r.dev.CreateTexture(&gfx.TextureDesc{Label: "shadows", Width: r.cfg.ShadowSize, Height: r.cfg.ShadowSize,
		Format: gfx.FormatDepth32Float, Usage: gfx.TextureRenderTarget | gfx.TextureSampled,
		Dimension: gfx.TextureDim2DArray, Layers: layers, Tag: gfx.MemShadow})
}

// fillMoon writes the moon's light. The view adds its shadows (fitMoon).
func fillMoon(f *gpuFrame, p *gfx.FramePacket) {
	if !moonLit(p) {
		return
	}
	angle := p.Moon.Angle
	if angle == 0 {
		angle = gfx.DefaultSunAngle
	}
	f.MoonDir = p.Moon.Direction.Normalize().Vec4(0)
	f.MoonColor = p.Moon.Color.Vec4(2 * float32(math.Tan(float64(max(angle, 0))/2)))
	f.LightExtra[2] = uint32(unshared(p.Moon.Channels))
}

// fitMoon fits the moon's projections to the view's slices (fitSlices).
func (r *Renderer) fitMoon(p *gfx.FramePacket, t *viewTargets) error {
	m := &t.moon
	n := min(r.cascades(), int(r.moon.layers))
	for len(m.uniform) < n {
		u, g, err := r.shadowUniform(fmt.Sprintf("moon.shadow%d", len(m.uniform)))
		if err != nil {
			return err
		}
		m.uniform, m.group = append(m.uniform, u), append(m.group, g)
	}
	dir := p.Moon.Direction.Normalize()
	for c, s := range t.slices[:n] {
		vp := sunMatrix(s.Vec3(), dir, s[3], float32(r.cfg.ShadowSize))
		r.frame.MoonCascades[c] = vp
		t.shadowVP[moonStart+c] = vp
		t.shadowReach[moonStart+c] = mgl32.Vec4{}
		t.shadowSkip[moonStart+c] = unshared(p.Moon.Channels)
	}
	m.cascades = n
	r.frame.MoonDir[3] = float32(n)
	r.frame.LightExtra[3] = r.shadowLayers()
	return nil
}

func (m *moonTargets) free(r *Renderer) {
	for i := range m.uniform {
		r.Defer(m.group[i].Resource())
		r.Defer(m.uniform[i].Resource())
	}
	*m = moonTargets{}
}

// shadowTarget returns the uniform and group of a logical shadow layer.
func (t *viewTargets) shadowTarget(layer int) (gfx.BufferID, gfx.BindGroupID) {
	if layer >= moonStart {
		return t.moon.uniform[layer-moonStart], t.moon.group[layer-moonStart]
	}
	return t.shadowU[layer], t.shadowG[layer]
}
