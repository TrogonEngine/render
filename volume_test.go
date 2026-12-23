package render

import (
	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
	"testing"
)

func TestVolumeTargets(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{SeparateShadowCasters: true})
	defer closeAll(t, r, dev)
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	id, err := r.CreateMesh(cube())
	if err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{id}, 128)
	for i := range p.Instances {
		p.Instances[i].Transform = mgl32.Translate3D(float32(i%2)*500, 0, -3)
	}
	p.Views[0].Width, p.Views[0].Height = 97, 63
	p.Environment.HalfResolutionAtmosphere = true
	p.Sun.Shadows = true
	draw := func() volumeTargets {
		t.Helper()
		p.Frame++
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
		return r.views[0].volume
	}
	if draw().air != 0 {
		t.Fatal("allocated for clear sky")
	}
	var separated uint32
	for _, b := range r.batches {
		if b.shadowOnly {
			separated += b.count
		}
	}
	if separated != 64 {
		t.Fatalf("separated %d offscreen casters, want 64", separated)
	}
	p.Environment.Fog = gfx.VolumetricFog{Density: .1, SunShafts: mgl32.Vec3{-1, 2, 1}}
	v := draw()
	if v.air == 0 || v.pipe == 0 || v.post == 0 || r.frame.CloudSteps[1] != 49 || r.frame.CloudSteps[2] != 32 {
		t.Fatal("incorrect odd-sized volume", v, r.frame.CloudSteps)
	}
	if r.frame.SunShafts[0] != 0 || r.frame.SunShafts[1] != 2 || r.frame.SunShafts[3] <= 0 {
		t.Fatal("shaft parameters", r.frame.SunShafts)
	}
	end := r.frame.SunShafts[3]
	for _, limit := range []float32{end / 2, end * 2} {
		p.Environment.Fog.SunShaftDistance = limit
		draw()
		if r.frame.SunShafts[3] != min(limit, end) || r.frame.FogLayer[3] != 200 {
			t.Fatal("incorrect shaft distance or fog clipped", r.frame.SunShafts, r.frame.FogLayer)
		}
	}
	p.Environment.HalfResolutionAtmosphere = false
	p.Sun.Shadows = false
	if draw().pipe != 0 || r.frame.CloudSteps[1] != 0 || r.frame.SunShafts[3] != 0 {
		t.Fatal("stale atmosphere")
	}
	p.Environment.HalfResolutionAtmosphere = true
	if draw() != v {
		t.Fatal("volume not reused")
	}
	p.Views[0].Width = 549
	if next := draw(); next.air == v.air || next.air == 0 || r.frame.CloudSteps[1] != 275 {
		t.Fatal("did not resize volume")
	}
	p.Views = append(p.Views, p.Views[0])
	p.Sun.Shadows = true
	draw()
	for _, b := range r.batches {
		if b.shadowOnly {
			t.Fatal("shared views used single-camera culling")
		}
	}
}
