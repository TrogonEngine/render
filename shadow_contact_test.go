package render

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/testscene"
)

// A low step lit at a grazing angle must cast a shadow on the floor
// immediately beside it. Disable all screen-space shading so that it
// cannot disguise separation between the caster and the shadow map.
func TestLowCasterContact(t *testing.T) {
	for _, paged := range []bool{false, true} {
		t.Run(map[bool]string{true: "paged", false: "fixed"}[paged], func(t *testing.T) {
			r := areaShadowRenderer(t, paged)
			p := &gfx.FramePacket{Environment: gfx.Environment{NoAO: true, NoContactShadows: true, NoBloom: true, Intensity: .001}}
			s := stage{t, r, p, 96, 96}
			p.Views = []gfx.View{{Width: 96, Height: 96, View: mgl32.LookAtV(mgl32.Vec3{0, .75, 0}, mgl32.Vec3{}, mgl32.Vec3{0, 0, -1}), Proj: gfx.PerspectiveReverseZ(1.2, 1, .1)}}
			floor := gfx.Instance{Mesh: s.mesh(testscene.QuadMesh()), Color: mgl32.Vec4{1, 1, 1, 1}, Transform: mgl32.Ident4()}
			step := floor
			step.Transform = mgl32.Translate3D(-1, .038, 0)
			light := mgl32.Vec3{1, -.5, 0}.Normalize()
			for _, sun := range []bool{true, false} {
				p.Lights = nil
				p.Sun = gfx.DirectionalLight{}
				white := mgl32.Vec3{1, 1, 1}
				if sun {
					p.Sun = gfx.DirectionalLight{Direction: light, Color: white, Shadows: true, Angle: -1, ShadowDistance: 5}
				} else {
					p.Lights = []gfx.Light{{Type: gfx.LightSpot, Position: mgl32.Vec3{-2, 1, 0}, Direction: light, Color: white, Range: 5, Intensity: 5, Radius: -1, Shadows: true}}
				}
				p.Instances = []gfx.Instance{floor}
				open := s.draw()
				p.Instances = append(p.Instances, step)
				blocked := s.draw()
				near := int(blocked.NRGBAAt(49, 48).R)
				ref := int(open.NRGBAAt(49, 48).R)
				if ref < 50 || near > ref/2 || int(blocked.NRGBAAt(68, 48).R) < ref/2 {
					t.Fatalf("sun=%t step shadow at x=1.6 cm: %d, unobstructed: %d, beyond step: %d", sun, near, ref, blocked.NRGBAAt(68, 48).R)
				}
			}
		})
	}
}

// The sun shines on the front of a pillar. The floor it stands on must not
// shade its lowest pixels: nothing hides them from the sun.
func TestWallFootStaysLit(t *testing.T) {
	r := areaShadowRenderer(t, false)
	p := &gfx.FramePacket{Environment: gfx.Environment{NoAO: true, NoContactShadows: true, NoBloom: true, Intensity: .001}}
	s := stage{t, r, p, 480, 270}
	p.Views = []gfx.View{{Width: 480, Height: 270, View: mgl32.LookAtV(mgl32.Vec3{0, 2.5, 4.5}, mgl32.Vec3{0, .5, 0}, mgl32.Vec3{0, 1, 0}), Proj: gfx.PerspectiveReverseZ(.96, 480./270, .1)}}
	white := mgl32.Vec4{1, 1, 1, 1}
	cube := s.mesh(testscene.CubeMesh())
	p.Instances = []gfx.Instance{{Mesh: s.mesh(testscene.QuadMesh()), Color: white, Transform: mgl32.Scale3D(30, 1, 30)}}
	for x := range 3 {
		p.Instances = append(p.Instances, gfx.Instance{Mesh: cube, Color: white,
			Transform: mgl32.Translate3D(float32(x-1)*1.5, 1, 0).Mul4(mgl32.Scale3D(.6, 2, .6))})
	}
	p.Sun = gfx.DirectionalLight{Direction: mgl32.Vec3{-.4, -.45, -.8}, Color: mgl32.Vec3{1, 1, 1}, ShadowDistance: 40}
	open := s.draw()
	p.Sun.Shadows = true
	shaded := s.draw()
	// The columns of the middle pillar's front, down to the floor.
	dark, seen := 0, 0
	for y := 100; y < 270; y++ {
		for x := 215; x < 265; x++ {
			a, b := int(open.NRGBAAt(x, y).R), int(shaded.NRGBAAt(x, y).R)
			seen++
			if b < a*9/10 {
				dark++
				t.Logf("%d,%d: %d without shadows, %d with them", x, y, a, b)
			}
		}
	}
	if dark > 0 {
		t.Errorf("%d of %d sunlit pixels are in shadow", dark, seen)
	}
}
