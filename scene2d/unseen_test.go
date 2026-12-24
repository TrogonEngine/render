package scene2d

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
)

// Particles that are only hot air have nothing to show in 2D.
func TestUnseenParticles(t *testing.T) {
	fx := gfx.FramePacket{Looks: []gfx.ParticleLook{{Blend: gfx.ParticleUnseen, Heat: 1}, {Blend: gfx.ParticleAdditive}}}
	for look := range uint32(3) {
		fx.Billboards = append(fx.Billboards, gfx.Billboard{HalfSize: mgl32.Vec2{2, 2}, Color: mgl32.Vec4{1, 1, 1, 1}, Look: look})
	}
	var p Pass
	p.place(Camera{Scale: 1}, &Lighting{}, 0, &Effects{Packet: &fx})
	if len(p.particles) != 2 {
		t.Errorf("%d of 3 particles drawn, want 2", len(p.particles))
	}
}
