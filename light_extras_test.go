package render

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/testscene"
)

// plate is a level square of side 1 around the origin that faces up and
// down, to cast shadows from either side.
func plate() *gfx.MeshData {
	return &gfx.MeshData{Label: "plate", Vertices: []float32{
		-.5, 0, .5, 0, 1, 0, .5, 0, .5, 0, 1, 0, .5, 0, -.5, 0, 1, 0, -.5, 0, -.5, 0, 1, 0,
	}, Indices: []uint32{0, 1, 2, 0, 2, 3, 0, 2, 1, 0, 3, 2}}
}

// lightStage is a dark scene of plates seen from 6 m above: a pixel is about
// .13 m, x to the right and z down, the origin in the middle.
type lightStage struct {
	r     *Renderer
	p     *gfx.FramePacket
	plate gfx.MeshID
}

func newLightStage(t *testing.T, paged bool) *lightStage {
	t.Helper()
	return stageOf(t, areaShadowRenderer(t, paged))
}

func stageOf(t *testing.T, r *Renderer) *lightStage {
	t.Helper()
	id, err := r.CreateMesh(plate())
	if err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{id}, 0)
	p.Sun = gfx.DirectionalLight{}
	p.Environment = gfx.Environment{NoBloom: true, NoAO: true, NoContactShadows: true}
	v := &p.Views[0]
	v.Width, v.Height = 64, 64
	v.Proj = gfx.PerspectiveReverseZ(1.2, 1, .1)
	v.View = mgl32.LookAtV(mgl32.Vec3{0, 6, 0}, mgl32.Vec3{}, mgl32.Vec3{0, 0, -1})
	return &lightStage{r, p, id}
}

// add places a plate of w by d metres and returns it.
func (s *lightStage) add(x, y, z, w, d float32) *gfx.Instance {
	s.p.Instances = append(s.p.Instances, gfx.Instance{Mesh: s.plate, Color: mgl32.Vec4{1, 1, 1, 1},
		Transform: mgl32.Translate3D(x, y, z).Mul4(mgl32.Scale3D(w, 1, d))})
	return &s.p.Instances[len(s.p.Instances)-1]
}

func (s *lightStage) draw(t *testing.T) func(x, y int) [3]byte {
	t.Helper()
	return softwareView(t, s.r, s.p)
}

func TestLightChannels(t *testing.T) {
	s := newLightStage(t, false)
	s.add(-2, 0, 0, 3.9, 6).Channels = 1
	s.add(2, 0, 0, 3.9, 6).Channels = 2
	s.p.Sun = gfx.DirectionalLight{Direction: mgl32.Vec3{0, -1, 0}, Color: mgl32.Vec3{0, .5, 0}, Channels: 2}
	s.p.Lights = []gfx.Light{
		{Position: mgl32.Vec3{0, 3, 0}, Color: mgl32.Vec3{1, 0, 0}, Intensity: 6, Range: 20, Channels: 1},
		{Type: gfx.LightDisc, Width: 1, Position: mgl32.Vec3{0, 3, 0}, Direction: mgl32.Vec3{0, -1, 0}, Color: mgl32.Vec3{0, 0, 1}, Intensity: 6, Range: 20, Channels: 4 | 2},
	}
	at := s.draw(t)
	if l, r := at(16, 32), at(48, 32); l[0] < 60 || l[1] > 20 || l[2] > 20 || r[0] > 20 || r[1] < 60 || r[2] < 60 {
		t.Fatalf("left %v, want the red light alone; right %v, want the green sun and the blue disc", l, r)
	}
	// No channels is all of them, on either side.
	s.p.Instances[0].Channels = 0
	if l := s.draw(t)(16, 32); l[0] < 60 || l[1] < 60 || l[2] < 60 {
		t.Fatalf("left in every channel is %v, want all three lights", l)
	}
	s.p.Sun.Channels, s.p.Lights[0].Channels, s.p.Lights[1].Channels = 0, 0, 0
	if s.draw(t); s.r.lightExtras.on {
		t.Error("lights in every channel still draw with the extra lighting")
	}
}

// An instance that a light does not reach casts none of its shadows, and
// moving it into the light's channel alone brings the shadow back.
func TestLightChannelShadows(t *testing.T) {
	sideBySide(t)
	for _, paged := range []bool{false, true} {
		s := newLightStage(t, paged)
		s.add(0, 0, 0, 8, 8)
		s.add(0, 1.5, 0, 1, 1).Channels = 2
		roof := &s.p.Instances[1]
		// The camera looks past the roof: both lights throw its shadow left.
		lamp := gfx.Light{Position: mgl32.Vec3{2, 3, 0}, Color: mgl32.Vec3{1, 1, 1}, Intensity: 8, Range: 20, Shadows: true, Radius: -1, Channels: 1}
		sun := gfx.DirectionalLight{Direction: mgl32.Vec3{-1.3, -1, 0}, Color: mgl32.Vec3{1, 1, 1}, Shadows: true, Angle: -1, Channels: 1}
		for _, name := range []string{"lamp", "sun"} {
			s.p.Sun, s.p.Lights = gfx.DirectionalLight{}, nil
			if name == "lamp" {
				s.p.Lights = []gfx.Light{lamp}
			} else {
				s.p.Sun = sun
			}
			roof.Channels = 2
			open := s.draw(t)(16, 32)
			roof.Channels = 3
			shaded := s.draw(t)(16, 32)
			roof.Channels = 2
			again := s.draw(t)(16, 32)
			if luma(open) < 60 || luma(shaded) > 20 || again != open {
				t.Errorf("%s, paged %v: floor %v, in the roof's shadow %v, then %v", name, paged, open, shaded, again)
			}
		}
	}
}

// What a mirror shows keeps to the light channels as well: the wall behind
// the camera takes the red lamp, not the blue one nor the green sun.
func TestLightChannelReflection(t *testing.T) {
	s, at := mirrorStage(t)
	p := s.p
	p.Instances[1].Channels = 1
	lamp := gfx.Light{Position: mgl32.Vec3{0, 0, 4}, Range: 5, Intensity: 8}
	red, blue := lamp, lamp
	red.Color, red.Channels = mgl32.Vec3{1, 0, 0}, 1
	blue.Color, blue.Channels = mgl32.Vec3{0, 0, 1}, 2
	p.Lights = []gfx.Light{red, blue}
	p.Sun = gfx.DirectionalLight{Direction: mgl32.Vec3{0, -1, 1}, Color: mgl32.Vec3{0, 1, 0}, Channels: 2}
	if c := at(); c[0] < 60 || c[1] > 20 || c[2] > 20 {
		t.Errorf("reflected wall %v, want the red lamp alone", c)
	}
	p.Instances[1].Channels = 0
	if c := at(); c[0] < 60 || c[1] < 60 || c[2] < 60 {
		t.Errorf("reflected wall in every channel %v, want all three", c)
	}
}

// mirrorStage is a camera before a mirror with a wall, instance 1, behind
// it. The function draws and returns what the mirror shows of the wall.
func mirrorStage(t *testing.T) (*stage, func() [3]byte) {
	t.Helper()
	s := newStage(t, 35, 33, Config{AntiAliasing: AAOff})
	p := s.p
	p.Environment = gfx.Environment{RayTracing: true, Intensity: .001, Exposure: 1, NoBloom: true}
	white := mgl32.Vec4{1, 1, 1, 1}
	mirror, err := s.r.CreateMaterial(&gfx.MaterialDesc{Params: gfx.MaterialParams{BaseColor: white, Metallic: 1, Roughness: .04}})
	if err != nil {
		t.Fatal(err)
	}
	cube := s.mesh(testscene.CubeMesh())
	p.Instances = []gfx.Instance{
		{Mesh: cube, Material: mirror, Transform: mgl32.Translate3D(0, 0, -3).Mul4(mgl32.Scale3D(3, 3, .1)), Color: white},
		{Mesh: cube, Transform: mgl32.Translate3D(0, 0, 7).Mul4(mgl32.Scale3D(3, 3, .1)), Color: white},
	}
	p.Sun = gfx.DirectionalLight{}
	return s, func() [3]byte {
		p.Frame++
		img := s.draw()
		if s.r.lastIncomp {
			waitRayLights(s.r)
			img = s.draw()
		}
		c := img.NRGBAAt(17, 16)
		return [3]byte{c.R, c.G, c.B}
	}
}

// waitRayLights waits for the ray programs with the extra lighting: a
// driver can take longer for its first build of one than draw waits.
func waitRayLights(r *Renderer) {
	for i := range r.rayLights {
		if done := r.rayLights[i].done; done != nil {
			<-done
		}
	}
}

// Ordinary lights trace with the ordinary ray program. The other is built
// when a light first needs it, off the frame, and freed with the renderer.
func TestRayLightVariant(t *testing.T) {
	s, at := mirrorStage(t)
	p := s.p
	r := s.r
	p.Lights = []gfx.Light{{Position: mgl32.Vec3{0, 0, 4}, Range: 5, Intensity: 8, Color: mgl32.Vec3{1, 1, 1}}}
	plain := at()
	if r.rayLights != (rayLightExtras{}) {
		t.Fatal("an ordinary light builds the extra ray program")
	}
	p.Lights[0].Channels = 1
	if got := at(); got != plain || r.rayLights[0].id == 0 && r.rayLights[1].id == 0 {
		t.Errorf("a light in channel 1 on a wall in every channel gives %v, want %v from the variant", got, plain)
	}
	p.Lights[0].Channels = 0
	if got := at(); got != plain || r.lightExtras.on {
		t.Errorf("back in every channel %v, want %v", got, plain)
	}
}
