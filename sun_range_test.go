package render

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// A roof out of the camera's line of sight shades the centre of a
// horizontal floor. Look straight down, varying only view depth.
func TestSunRange(t *testing.T) {
	sideBySide(t)
	r := cloudRenderer(t)
	quad := func(w float32) gfx.MeshID {
		id, err := r.CreateMesh(&gfx.MeshData{Label: "tile", Vertices: []float32{
			-w, 0, w, 0, 1, 0, w, 0, w, 0, 1, 0, w, 0, -w, 0, 1, 0, -w, 0, -w, 0, 1, 0,
		}, Indices: []uint32{0, 1, 2, 0, 2, 3}})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	p := packet([]gfx.MeshID{quad(64), quad(10)}, 2)
	p.Instances[1].Transform = mgl32.Translate3D(-15, 15, 0)
	p.Sun.Direction = mgl32.Vec3{1, -1, 0}
	p.Sun.Shadows = true
	p.Sun.ShadowDistance = 40
	p.Environment.NoBloom, p.Environment.NoAO = true, true
	img := make([]byte, 64*32*4)
	sample := func(z float32) int {
		p.Frame++
		p.Views[0].View = mgl32.LookAtV(mgl32.Vec3{0, z, 0}, mgl32.Vec3{}, mgl32.Vec3{0, 0, -1})
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
		if err := r.ReadView(0, img); err != nil {
			t.Fatal(err)
		}
		sum := 0
		for y := 15; y <= 16; y++ {
			for x := 31; x <= 32; x++ {
				sum += int(img[(64*y+x)*4])
			}
		}
		return sum / 4
	}
	var values [13]int
	for i := range values {
		values[i] = sample(35 + float32(i)*.5)
	}
	t.Logf("centre red from 35 through 41 m every 0.5 m: %v", values)
	change := values[12] - values[0]
	if change < 20 {
		t.Fatal("missing full shadow or sun")
	}
	for i := 1; i < len(values); i++ {
		if step := values[i] - values[i-1]; step < -3 || step*2 > change {
			t.Fatalf("shadow edge at %.1f m", 35+float32(i)*.5)
		}
	}

	// Beyond the map, distant clouds still attenuate the direct light.
	p.Environment.Clouds = gfx.CloudLayer{BaseHeight: 48, Thickness: 8, Coverage: 1, Density: .8, Scale: 4}
	clear := sample(41)
	p.Environment.Clouds.ShadowStrength = 1
	covered := sample(41)
	if covered+10 >= clear {
		t.Fatalf("lost cloud cover beyond sun map: covered %d, clear %d", covered, clear)
	}
}
