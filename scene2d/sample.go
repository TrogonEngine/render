package scene2d

import (
	"image/color"

	"github.com/trogonengine/core"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/testscene"
)

// Sample is the NEXT-02 sample: a 40 by 24 unit 2D scene of overlapping
// sprites, drawn alone or as an overlay on the engine's 3D test scene. The
// same code runs headlessly (the tests) and on screen (cmd/scene2d): input
// goes through [Sample.Apply] and every frame through [Sample.Frame].
type Sample struct {
	Scene   Scene
	Pass    *Pass
	Integer bool // integer scaling (pixel art); fractional fills the view
	Over3D  bool // draw the 3D test scene under the sprites

	meshes testscene.Meshes
	quads  []Quad
}

// The sample's world size, in world units.
const (
	SampleWidth  = 40
	SampleHeight = 24
)

// SampleSprites returns the sample's sprites: a frame round the world, a
// see-through panel for the 3D scene, three overlapping tiles where order
// shows, and a fixed marker drawn over everything.
func SampleSprites() []Sprite {
	return []Sprite{
		{Name: "frame-top", Rect: Rect{0, 0, 40, 2}, Layer: -1, Color: color.NRGBA{40, 44, 52, 255}, Fixed: true},
		{Name: "frame-bottom", Rect: Rect{0, 22, 40, 2}, Layer: -1, Color: color.NRGBA{40, 44, 52, 255}, Fixed: true},
		{Name: "red", Rect: Rect{4, 5, 10, 8}, Color: color.NRGBA{220, 50, 47, 255}},
		{Name: "green", Rect: Rect{10, 9, 10, 8}, Color: color.NRGBA{60, 180, 75, 255}},
		{Name: "blue", Rect: Rect{7, 12, 9, 7}, Layer: -1, Color: color.NRGBA{40, 90, 220, 255}},
		{Name: "marker", Rect: Rect{30, 4, 5, 5}, Layer: 100, Color: color.NRGBA{250, 200, 30, 255}, Fixed: true},
	}
}

// NewSample registers the overlay pass on r and uploads the 3D scene's
// meshes.
func NewSample(r gfx.Renderer) (*Sample, error) {
	p, err := Register(r)
	if err != nil {
		return nil, err
	}
	m, err := testscene.Upload(r)
	if err != nil {
		return nil, err
	}
	return &Sample{Scene: Scene{Width: SampleWidth, Height: SampleHeight, Sprites: SampleSprites()}, Pass: p, meshes: m}, nil
}

// Apply feeds input events to the scene, in order.
func (s *Sample) Apply(events ...core.InputEvent) {
	for _, ev := range events {
		s.Scene.Apply(ev)
	}
}

// Frame fits the camera to a width by height view, hands the sprites to
// the overlay and fills p with the view and, with Over3D, the 3D scene.
// target says where the view draws.
func (s *Sample) Frame(p *gfx.FramePacket, width, height uint32, target gfx.ViewTarget) {
	s.Scene.Fit(width, height, s.Integer)
	s.quads = s.Scene.Quads(s.quads[:0])
	s.Pass.Set(s.quads)
	v := testscene.View(width, height)
	v.Target = target
	p.Views = append(p.Views, v)
	p.Sun = testscene.Sun()
	if s.Over3D {
		p.Instances = testscene.AppendInstances(p.Instances, s.meshes)
	}
}
