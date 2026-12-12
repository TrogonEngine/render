package render

import (
	"testing"
	"time"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

func TestPresetSwitch(t *testing.T) {
	r, dev := newRenderer(t, null.Config{Lag: 2}, Config{})
	defer closeAll(t, r, dev)
	m, err := r.CreateMesh(cube())
	if err != nil {
		t.Fatal(err)
	}
	if err = r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{m}, 1)
	p.Views[0].Width, p.Views[0].Height = 320, 180
	p.Sun.Shadows = true
	p.Billboards = []gfx.Billboard{{Position: mgl32.Vec3{0, 0, -2}}}
	for i := range 6 {
		p.Lights = append(p.Lights, gfx.Light{Type: gfx.LightSpot, Position: mgl32.Vec3{float32(i), 2, 0}, Direction: mgl32.Vec3{0, -1, 0}, Color: mgl32.Vec3{1, 1, 1}, Intensity: 10, Range: 50, Shadows: true})
	}
	for _, name := range []string{"Default", "Low", "Low", "Default", "High", "Low", "Default"} {
		if err = r.SetPreset(name); err != nil {
			t.Fatal(err)
		}
		if err = r.PrewarmBuiltins(); err != nil {
			t.Fatal(err)
		}
		if err = r.Render(p); err != nil {
			t.Fatal(err)
		}
		s := r.Stats()
		v := &r.views[0]
		if s.Preset != name || s.OutputWidth != 320 || s.OutputHeight != 180 {
			t.Fatal(s.Preset, s.OutputWidth, s.OutputHeight)
		}
		var passes, resolves int
		for _, pass := range dev.LastSubmit().Passes {
			if v.msColor != 0 && pass.Color.Target == v.msColor {
				passes++
				if pass.Depth.Target != v.msDepth || pass.Depth.Target == v.depth || (passes == 1) != (pass.Depth.Load == gfx.LoadClear) {
					t.Fatal("wrong per-sample depth", pass)
				}
			}
			if pass.Color.Resolve != 0 {
				resolves++
				if pass.Color.Resolve != v.hdr || pass.Color.Target != v.msColor || passes != 2 {
					t.Fatal("early or invalid resolve", pass)
				}
			}
		}
		if name == "Low" {
			if s.SceneSamples != 1 || v.msDepth != 0 || v.msColor != 0 || resolves != 0 {
				t.Fatal("Low retained MSAA")
			}
		} else if s.SceneSamples != 4 || passes != 2 || resolves != 1 {
			t.Fatal(name, s.SceneSamples, passes, resolves)
		}
		switch name {
		case "Low":
			if v.w != 240 || v.h != 135 || v.cascades != 1 || v.slots != 4 || v.aoOn || r.frame.Soft[1] != 0 || v.bloomUsed[0] != [2]uint32{60, 33} || v.rtOn {
				t.Fatal(name, v.w, v.h, v.cascades, v.slots, v.aoOn, v.bloomUsed[0])
			}
		case "Default":
			if v.w != 320 || v.h != 180 || v.cascades != 3 || v.slots != 6 || !v.aoOn || v.bloomUsed[0] != [2]uint32{160, 90} || v.rtOn {
				t.Fatal(name, v.w, v.h, v.cascades, v.slots, v.aoOn, v.bloomUsed[0])
			}
		case "High":
			deadline := time.Now().Add(3 * time.Second)
			for !v.rtOn && time.Now().Before(deadline) {
				time.Sleep(time.Millisecond)
				if err = r.Render(p); err != nil {
					t.Fatal(err)
				}
			}
			if !v.rtOn {
				t.Fatal("no ray tracing")
			}
		}
	}
	if r.SetPreset("unknown") == nil || r.Stats().Preset != "Default" {
		t.Fatal("accepted invalid preset")
	}
}
