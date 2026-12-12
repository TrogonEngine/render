package render

import (
	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
	"testing"
)

// Force every light into the frustum to stress the 256 limit even
// though the actual gallery has boards on opposite walls.
func TestGalleryLightBudget(t *testing.T) {
	t.Run("refgame.r4.lights", func(t *testing.T) {
		r, dev := newRenderer(t, null.Config{}, Config{})
		defer closeAll(t, r, dev)
		m, err := r.CreateMesh(cube())
		if err != nil {
			t.Fatal(err)
		}
		if err := r.PrewarmBuiltins(); err != nil {
			t.Fatal(err)
		}
		p := packet([]gfx.MeshID{m}, 1)
		fill := func(n int) {
			for i := len(p.Lights); i < n; i++ {
				l := gfx.Light{Position: mgl32.Vec3{float32(i%20)*.14 - 1.4, float32(i/20)*.14 - .84, -3}, Color: mgl32.Vec3{1, .53, .13}, Intensity: .12, Range: .6}
				if i >= 208 && i < 213 {
					l.Shadows = true
					if i != 212 {
						l.Type = gfx.LightSpot
						l.Direction = mgl32.Vec3{0, 0, -1}
					}
				}
				p.Lights = append(p.Lights, l)
			}
		}
		fill(213)
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
		if s := r.Stats().Lights; s.Lights != 213 || s.Overflow != 0 || s.ClusterOverflow != 0 || s.Shadowed != 5 || s.ShadowOverflow != 0 {
			t.Fatal(s)
		}
		fill(260)
		var selected [260]bool
		for frame := range 10 {
			p.Views[0].View = mgl32.Translate3D(float32(frame)*.003, 0, 0)
			if err := r.Render(p); err != nil {
				t.Fatal(err)
			}
			s := r.Stats().Lights
			if s.Lights != 256 || s.Overflow != 4 || s.ClusterOverflow != 0 {
				t.Fatal(s)
			}
			v := &r.views[0]
			for i := range selected {
				on := v.picked[i] == v.frames
				if frame > 0 && selected[i] != on {
					t.Fatalf("light %d popped at frame %d", i, frame)
				}
				selected[i] = on
			}
		}
		if n := testing.AllocsPerRun(30, func() {
			if err := r.Render(p); err != nil {
				panic(err)
			}
		}); n != 0 {
			t.Fatalf("%.0f allocs/frame", n)
		}
	})
}
