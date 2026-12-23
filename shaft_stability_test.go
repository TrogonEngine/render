package render

import (
	"os"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/testscene"
	"github.com/trogonengine/render/wgpu"
)

// A stationary, backlit row of thin slats should not scintillate when the
// atmosphere history advances. Keep all other sources of light static.
func TestSunShaftStability(t *testing.T) {
	backend := gfx.Backend(os.Getenv("GOD3_GFX_BACKEND"))
	if backend == "" {
		backend = gfx.BackendSoftware
	}
	dev, err := wgpu.Open(wgpu.Config{Backend: backend})
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	r, err := New(dev, Config{TemporalAtmosphere: true, AntiAliasing: AAOff, NoBackgroundPrewarm: true, ShadowSize: 128, ProbeSize: 16})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	id, err := r.CreateMesh(testscene.CubeMesh())
	if err != nil {
		t.Fatal(err)
	}
	if err = r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{id}, 9)
	p.Sun = gfx.DirectionalLight{Direction: mgl32.Vec3{.084, -.21, 1}.Normalize(), Color: mgl32.Vec3{1.65, .95, .55}, ShadowDistance: 32, Shadows: true}
	p.Environment = gfx.Environment{NoBloom: true, NoAO: true, NoContactShadows: true, HalfResolutionAtmosphere: true, Fog: gfx.VolumetricFog{Density: .012, Start: .5, Distance: 65, SunShaftDistance: 19, Steps: 24}}
	for i := range p.Instances {
		p.Instances[i].Transform = mgl32.Translate3D(float32(i-4)*1.4, 0, -8).Mul4(mgl32.Scale3D(.23, 2.6, .2))
	}
	draw := func() []byte {
		t.Helper()
		p.Frame++
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
		pix := make([]byte, 64*32*4)
		if err := r.ReadView(0, pix); err != nil {
			t.Fatal(err)
		}
		return pix
	}
	difference := func(a, b []byte) (int, int) {
		var total, peak int
		for i := range a {
			if i%4 == 3 {
				continue
			}
			delta := int(max(a[i], b[i]) - min(a[i], b[i]))
			total += delta
			peak = max(peak, delta)
		}
		return total, peak
	}
	off := draw()
	p.Environment.Fog.SunShafts = mgl32.Vec3{1.55, 1.41, 1.26}
	first := draw()
	change, _ := difference(off, first)
	if change < 64*32*3 {
		t.Fatal("missing in-scattering")
	}
	for i := range 3 {
		if _, peak := difference(first, draw()); peak > 2 {
			t.Errorf("static shafts flickered by %d levels on frame %d", peak, i)
		}
	}
	// Move the camera laterally. Inspect the open sky above the slats,
	// avoiding real moving silhouettes and surface shadow boundaries.
	prev := first
	const skyBytes = 64 * 5 * 4
	for frame := range 8 {
		p.Views[0].View = mgl32.Translate3D(-.025*float32(frame+1), 0, 0)
		next := draw()
		if _, peak := difference(prev[:skyBytes], next[:skyBytes]); peak > 5 {
			t.Errorf("shaft jumped by %d levels during pan on frame %d", peak, frame)
		}
		prev = next
	}
}
