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
