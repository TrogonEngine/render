package scenerender

import (
	"uuid"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/core/contracts/world"
)

// drawPortal adds a mirror, or an opening to where another entity stands.
func (p *Plugin) drawPortal(e world.Entity) bool {
	c := p.portals.Get(e)
	g := p.pose(e)
	if g == nil || !(c.Width > 0) || !(c.Height > 0) {
		return true
	}
	at, ok := modelMatrix(g)
	if !ok {
		return true
	}
	// The kept snapshot does not follow the exit.
	p.snapshot.transient = true
	var exit *mgl32.Mat4
	if c.Exit != (uuid.UUID{}) {
		to, ok := p.store.Lookup(c.Exit)
		if !ok {
			return true
		}
		if g = p.pose(to); g == nil {
			return true // not placed yet
		}
		m, ok := modelMatrix(g)
		if !ok {
			return true
		}
		exit = &m
	}
	p.packet.Portals = append(p.packet.Portals, c.Portal(at, exit))
	return true
}

// screenEntry is the picture on an entity's gfx.screen.
type screenEntry struct {
	tex        gfx.TextureID
	mat        gfx.MaterialID
	w, h       uint32
	brightness float32
	seen       uint64 // the extraction that last drew it
	failed     bool
}

// screenFor returns the material that shows what the camera of e's
// gfx.screen sees, and adds the camera's view. It is zero for an entity
// that has no screen, or no camera yet.
func (p *Plugin) screenFor(e world.Entity) gfx.MaterialID {
	c := p.screens.Get(e)
	if c == nil || c.Width == 0 || c.Height == 0 {
		return 0
	}
	id := p.store.ID(e)
	entry := p.screenPictures[id]
	if p.capture != nil {
		// A capture has its own views. It sees the last picture.
		if entry != nil {
			return entry.mat
		}
		return 0
	}
	p.snapshot.transient = true // the camera moves on its own
	maker, ok := p.r.(gfx.ViewTextures)
	if !ok || p.viewRect.Empty() {
		return 0
	}
	eye, ok := p.store.Lookup(c.Camera)
	if !ok || p.cameras.Get(eye) == nil {
		return 0
	}
	g := p.pose(eye)
	if g == nil || !finite3(g.Position) || !finite4(g.Rotation.V.Vec4(g.Rotation.W)) || g.Rotation.Len() == 0 {
		return 0
	}
	if entry == nil {
		entry = &screenEntry{}
		if p.screenPictures == nil {
			p.screenPictures = map[uuid.UUID]*screenEntry{}
		}
		p.screenPictures[id] = entry
	}
	if entry.w != c.Width || entry.h != c.Height || entry.brightness != c.Brightness {
		p.freeScreen(entry)
		*entry = screenEntry{w: c.Width, h: c.Height, brightness: c.Brightness}
	}
	entry.seen = p.extracted
	if entry.mat == 0 && !entry.failed {
		var err error
		if entry.tex, err = maker.CreateViewTexture("screen", c.Width, c.Height); err == nil {
			entry.mat, err = p.r.CreateMaterial(glowing(entry.tex, c.Brightness))
		}
		if err != nil {
			p.log.Error("scenerender: a gfx.screen has no picture", "entity", id, "err", err)
			p.freeScreen(entry)
			entry.failed = true
		}
	}
	if entry.mat == 0 {
		return 0
	}
	cam := p.cameras.Get(eye)
	var lens gfx.Lens
	if l := p.lenses.Get(eye); l != nil {
		lens = l.Lens()
	}
	p.packet.Views = append(p.packet.Views, gfx.View{
		Target: gfx.TargetTexture, Texture: entry.tex, Width: c.Width, Height: c.Height,
		Interval: max(c.Interval, 0), WhenSeen: true,
		View:  viewMatrix(g),
		Proj:  gfx.PerspectiveReverseZ(cam.FovY, float32(c.Width)/float32(c.Height), cam.Near),
		Clear: gfx.Color{R: float64(cam.Clear[0]), G: float64(cam.Clear[1]), B: float64(cam.Clear[2]), A: float64(cam.Clear[3])},
		Lens:  lens,
	})
	return entry.mat
}

// glowing is the material of a display that shows tex.
func glowing(tex gfx.TextureID, brightness float32) *gfx.MaterialDesc {
	d := &gfx.MaterialDesc{Label: "screen", Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{.01, .01, .01, 1}, Roughness: .3,
		Emissive: mgl32.Vec3{brightness, brightness, brightness}}}
	d.Textures.Emissive = tex
	return d
}

func (p *Plugin) freeScreen(s *screenEntry) {
	if s.mat != 0 {
		_ = p.r.DestroyMaterial(s.mat)
	}
	if s.tex != 0 {
		_ = p.r.DestroyTexture(s.tex)
	}
	s.mat, s.tex = 0, 0
}

// sweepScreens frees the pictures of screens that the packet in the
// renderer's hands and the one before it no longer show.
func (p *Plugin) sweepScreens() {
	for id, s := range p.screenPictures {
		if s.seen+2 < p.extracted {
			p.freeScreen(s)
			delete(p.screenPictures, id)
		}
	}
}
