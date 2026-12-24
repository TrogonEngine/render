package render

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/testscene"
)

func checkReference(t *testing.T) {
	// Odd dimensions force partial workgroups on both axes and a second
	// strip. A centre-only check cannot detect reuse of the first strip.
	s, d := newParityStage(t, 81, 79, Config{NoBackgroundPrewarm: true, AntiAliasing: AAOff, HardwareRayQueries: true})
	p := s.p
	white := mgl32.Vec4{1, 1, 1, 1}
	p.Sun = gfx.DirectionalLight{Direction: mgl32.Vec3{0, 0, -1}, Color: white.Vec3(), Ambient: .1, Shadows: true}
	p.Lights = []gfx.Light{{Position: mgl32.Vec3{1, 0, 0}, Intensity: 2, Range: 8, Color: white.Vec3()}}
	p.Instances = []gfx.Instance{{MotionID: 7, Mesh: s.mesh(testscene.CubeMesh()), Transform: mgl32.Translate3D(0, 0, -3), Color: mgl32.Vec4{1, .4, .1, 1}}}
	old := *p
	old.Instances = append([]gfx.Instance(nil), p.Instances...)
	old.Instances[0].Transform[12] = -.2
	settings := ReferenceSettings{Previous: &old, Samples: 4, Bounces: 3, Seed: 5, Raster: true}
	trace := func() *ReferenceFrame { return parityTrace(t, s, d, settings) }
	f := trace()
	idx := (s.h/2)*s.w + s.w/2
	for _, y := range []int{63, 64} {
		hit := f.Pixels[y*s.w+s.w/2]
		// The near face of the cube is at Z=-2.
		wantY := 2 * (1 - (float32(y)+.5)*2/float32(s.h)) / p.Views[0].Proj[5]
		if hit.Object != 1 || mgl32.Abs(hit.Position[1]-wantY) > .001 || hit.Raster[0] <= 0 {
			t.Fatalf("row %d hit %v raster %v, want world Y %.4f", y, hit.Position, hit.Raster, wantY)
		}
	}
	px := f.Pixels[idx]
	t.Log("native", s.r.HardwareRayQueriesActive(), "center", px)
	if px.Depth <= 1 || px.Depth >= 3 || px.Object != 1 || px.LightMask != 1 || px.Sun < .9 || px.Layers == 0 || px.Normal[2] < .9 || px.Motion[0] > -2 || px.Direct[0] < .2 || px.Indirect[0] < .02 || f.Pixels[0].Object != 0 {
		t.Fatal(px)
	}
	if other := trace().Pixels[idx]; other != px {
		t.Fatal("replay", px, other)
	}
	settings.Bounces = 1
	if direct := trace().Pixels[idx]; direct.Indirect.LenSqr() != 0 || direct.Direct != px.Direct {
		t.Fatal("bounce", direct)
	}
}

// TraceReference can use a hardware ray query or the portable compute
// traversal. Both paths must dispatch the integrator on the selected GPU.
func parityTrace(t *testing.T, s *stage, d *parityDevice, settings ReferenceSettings) *ReferenceFrame {
	t.Helper()
	total := func() int { return d.dispatches[s.r.reference[0]] + d.dispatches[s.r.reference[1]] }
	before := total()
	f, err := s.r.TraceReference(t.Context(), s.p, settings)
	if err != nil {
		t.Fatal(err)
	}
	if n := total() - before; n < (s.h+63)/64 {
		t.Fatalf("only %d reference dispatches for %d rows", n, s.h)
	}
	if f.Width != s.w || f.Height != s.h || len(f.Pixels) != s.w*s.h {
		t.Fatalf("reference shape %dx%d, %d pixels", f.Width, f.Height, len(f.Pixels))
	}
	for i, p := range f.Pixels {
		if !finite(p.Depth, p.Roughness, p.Sun, p.Motion[0], p.Motion[1]) || !finite(p.Direct[:]...) || !finite(p.Indirect[:]...) || !finite(p.Emission[:]...) ||
			!finite(p.Normal[:]...) || !finite(p.Albedo[:]...) || !finite(p.Position[:]...) || !finite(p.Irradiance[:]...) || !finite(p.Raster[:]...) {
			t.Fatalf("non-finite reference output at (%d,%d): %+v", i%s.w, i/s.w, p)
		}
	}
	return f
}
