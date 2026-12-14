// Package worldui shows game UI screens on panels in the 3D world, such as
// a terminal on a wall, and routes pointer input to their controls.
//
// A [Panel] holds a laid-out [gameui.Frame] and the image painted from it
// (with gameui/paint or by the game). [Pass] draws every panel after tone
// mapping, texel for texel, and tests each pixel against the scene depth,
// so geometry in front of a panel hides it.
//
// Input takes the same path as the drawing. [Pass.Pick] casts the
// pointer's pixel through the view onto the panels, finds the texel drawn
// there and hit-tests the frame at that texel's centre, so the hit area of
// a control is the pixels that show it, at any panel size, distance or
// angle. The scene depth under the pointer comes from the frame drawn
// ([Pass.SetProbe], [Pass.ProbeDepth]), so a control hidden behind
// geometry is not hit. [Clicker] turns presses and releases into exactly
// one activation per click.
package worldui

import (
	"fmt"
	"image"
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/gameui"
)

// Panel is a game UI screen on a parallelogram in the world. Its image
// spans Center ± Right ± Up: the image's left edge is at -Right, its top
// edge at +Up. The lengths of Right and Up are half the panel's width and
// height in world units. A panel faces both ways. Mount it a little in
// front of a wall: where the two are at the same depth, either can win.
type Panel struct {
	Center, Right, Up mgl32.Vec3
	Hidden            bool

	pass  *Pass
	frame *gameui.Frame
	w, h  int
	tex   gfx.TextureID
	group gfx.BindGroupID
}

// Frame returns the frame shown, which input is hit-tested against.
func (pl *Panel) Frame() *gameui.Frame { return pl.frame }

// Show uploads img, painted from frame, and hit-tests input against frame
// from now on, so drawing and input use the same snapshot. img must be the
// frame's viewport size, in premultiplied sRGB as image.RGBA stores it.
// Call it outside a frame; img can be reused once Show returns.
func (pl *Panel) Show(frame *gameui.Frame, img *image.RGBA) error {
	if pl.pass == nil {
		return fmt.Errorf("worldui: panel is closed")
	}
	if frame == nil || img == nil {
		return fmt.Errorf("worldui: expected a frame and an image")
	}
	w, h := img.Rect.Dx(), img.Rect.Dy()
	if v := frame.Viewport(); v.Width != float64(w) || v.Height != float64(h) {
		return fmt.Errorf("worldui: image is %dx%d, frame is %vx%v", w, h, v.Width, v.Height)
	}
	if w <= 0 || h <= 0 {
		return fmt.Errorf("worldui: empty image")
	}
	if w != pl.w || h != pl.h {
		pl.release()
		if err := pl.create(w, h); err != nil {
			return err
		}
	}
	pix := make([]byte, 0, w*h*4)
	for y := range h {
		i := img.PixOffset(img.Rect.Min.X, img.Rect.Min.Y+y)
		pix = append(pix, img.Pix[i:i+w*4]...)
	}
	if err := pl.pass.r.Device().WriteTexture(pl.tex, 0, 0, pix); err != nil {
		return err
	}
	pl.frame = frame
	return nil
}

func (pl *Panel) create(w, h int) error {
	dev := pl.pass.r.Device()
	tex, err := dev.CreateTexture(&gfx.TextureDesc{Label: "worldui.panel", Width: uint32(w), Height: uint32(h),
		Format: gfx.FormatRGBA8Unorm, Usage: gfx.TextureSampled | gfx.TextureCopyDst, Tag: gfx.MemTexture})
	if err != nil {
		return err
	}
	group, err := dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "worldui.panel", Layout: pl.pass.panelLayout,
		Entries: []gfx.BindGroupEntry{{Binding: 0, Texture: tex}}})
	if err != nil {
		pl.pass.r.Defer(tex.Resource())
		return err
	}
	pl.tex, pl.group, pl.w, pl.h = tex, group, w, h
	return nil
}

func (pl *Panel) release() {
	if pl.tex != 0 {
		pl.pass.r.Defer(pl.group.Resource())
		pl.pass.r.Defer(pl.tex.Resource())
	}
	pl.tex, pl.group, pl.w, pl.h, pl.frame = 0, 0, 0, 0, nil
}

// Close removes the panel from its pass and frees its texture after the
// frames that use it.
func (pl *Panel) Close() {
	if pl.pass == nil {
		return
	}
	pl.release()
	p := pl.pass
	for i, q := range p.panels {
		if q == pl {
			p.panels = append(p.panels[:i], p.panels[i+1:]...)
			break
		}
	}
	pl.pass = nil
}

func (pl *Panel) shown() bool { return !pl.Hidden && pl.frame != nil && pl.tex != 0 }

// Hit is what the pointer is over.
type Hit struct {
	// Panel is the nearest shown panel drawn on the pointer's pixel, or
	// would be if nothing hid it; nil if there is none.
	Panel *Panel
	// X and Y are the centre of the panel texel drawn on that pixel, in
	// the frame's physical pixels.
	X, Y float64
	// Depth is the panel's reverse-Z depth on that pixel.
	Depth float32
	// Occluded says the scene is nearer than the panel on that pixel, so
	// the panel is not drawn there.
	Occluded bool
	// Control says an enabled control of the panel's frame is at X, Y and
	// the panel is not occluded. Event is its widget and action.
	Control bool
	Event   gameui.Event
}

// Pick finds the panel and control drawn on the pixel under (x, y), in
// view v's pixels, with sceneDepth the reverse-Z scene depth on that pixel
// ([Pass.ProbeDepth]; 0 when nothing is drawn there).
func (p *Pass) Pick(v *gfx.View, x, y, sceneDepth float32) Hit {
	var best Hit
	for _, pl := range p.panels {
		if !pl.shown() {
			continue
		}
		c, ok := pl.coords(v, x, y)
		if !ok || best.Panel != nil && c.depth <= best.Depth {
			continue
		}
		tx := min(max(math.Floor(c.u*float64(pl.w)), 0), float64(pl.w-1)) + .5
		ty := min(max(math.Floor(c.v*float64(pl.h)), 0), float64(pl.h-1)) + .5
		best = Hit{Panel: pl, X: tx, Y: ty, Depth: c.depth, Occluded: c.depth < sceneDepth}
	}
	if best.Panel != nil && !best.Occluded {
		best.Event, best.Control = best.Panel.frame.Hit(best.X, best.Y)
	}
	return best
}

// coords are where a pixel's centre falls on a panel: image coordinates u
// and v from 0 to 1 (left to right, top to bottom), the corner weights a
// and b from -1 to 1 along Right and Up, and the reverse-Z depth.
type coords struct {
	u, v, a, b float64
	depth      float32
}

// coords solves for the point of the panel's plane that projects to the
// centre of the pixel under (x, y), as the rasterizer interpolates it. It
// reports whether that point is on the panel, in front of the camera.
func (pl *Panel) coords(v *gfx.View, x, y float32) (coords, bool) {
	if v.Width == 0 || v.Height == 0 {
		return coords{}, false
	}
	m := v.Proj.Mul4(v.View)
	clip := func(p mgl32.Vec3, w float32) [4]float64 {
		c := m.Mul4x1(p.Vec4(w))
		return [4]float64{float64(c[0]), float64(c[1]), float64(c[2]), float64(c[3])}
	}
	c0, cr, cu := clip(pl.Center, 1), clip(pl.Right, 0), clip(pl.Up, 0)
	px := math.Floor(float64(x)) + .5
	py := math.Floor(float64(y)) + .5
	nx := 2*px/float64(v.Width) - 1
	ny := 1 - 2*py/float64(v.Height)
	// clip(a, b) = c0 + a cr + b cu; its x and y divided by w are nx, ny.
	fx := func(c [4]float64) float64 { return c[0] - nx*c[3] }
	fy := func(c [4]float64) float64 { return c[1] - ny*c[3] }
	det := fx(cr)*fy(cu) - fx(cu)*fy(cr)
	if math.Abs(det) < 1e-12 {
		return coords{}, false // edge-on
	}
	a := (-fx(c0)*fy(cu) + fx(cu)*fy(c0)) / det
	b := (-fx(cr)*fy(c0) + fx(c0)*fy(cr)) / det
	w := c0[3] + a*cr[3] + b*cu[3]
	z := c0[2] + a*cr[2] + b*cu[2]
	c := coords{u: (a + 1) / 2, v: (1 - b) / 2, a: a, b: b, depth: float32(z / w)}
	return c, w > 0 && -1 <= a && a <= 1 && -1 <= b && b <= 1
}

// Clicker turns a pointer button's presses and releases into activations.
// A control activates once, on the release, when the button was pressed
// and released over the same visible control of the same panel. Repeated
// presses while the button is held and releases without a press do
// nothing.
type Clicker struct {
	down  bool
	panel *Panel
	id    gameui.ID
}

// Press starts a click on what h is over.
func (c *Clicker) Press(h Hit) {
	if c.down {
		return
	}
	c.down = true
	if h.Control {
		c.panel, c.id = h.Panel, h.Event.Source
	}
}

// Release ends the click and returns the control's event if it activates.
func (c *Clicker) Release(h Hit) (gameui.Event, bool) {
	if !c.down {
		return gameui.Event{}, false
	}
	panel, id := c.panel, c.id
	c.Cancel()
	if id == "" || !h.Control || h.Panel != panel || h.Event.Source != id {
		return gameui.Event{}, false
	}
	return h.Event, true
}

// Cancel drops a click in progress, as on losing focus.
func (c *Clicker) Cancel() { *c = Clicker{} }

// Pressed returns the panel and control held down, for painting their
// pressed state; nil and "" when there is none.
func (c *Clicker) Pressed() (*Panel, gameui.ID) { return c.panel, c.id }
