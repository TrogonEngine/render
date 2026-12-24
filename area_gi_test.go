package render

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/dynamicgi"
)

// A rectangle light facing a white wall, away from the floor the camera
// sees, lights that floor only by the wall's bounce: the dynamic GI picks
// the area light up. Facing the open sky it gives (almost) nothing.
func TestAreaLightGIPixels(t *testing.T) {
	r := effectsRenderer(t)
	floorData := floorMesh()
	// A wall 4 m high across z = -3, facing +Z, both sides.
	wallData := &gfx.MeshData{Label: "wall", Vertices: []float32{
		-6, 0, -3, 0, 0, 1, 6, 0, -3, 0, 0, 1, 6, 4, -3, 0, 0, 1, -6, 4, -3, 0, 0, 1,
	}, Indices: []uint32{0, 1, 2, 0, 2, 3, 0, 2, 1, 0, 3, 2}}
	floor, err := r.CreateMesh(floorData)
	if err != nil {
		t.Fatal(err)
	}
	wall, err := r.CreateMesh(wallData)
	if err != nil {
		t.Fatal(err)
	}
	src := dynamicgi.Sources{Meshes: map[gfx.MeshID]*gfx.MeshData{floor: floorData, wall: wallData}}
	p := packet([]gfx.MeshID{floor, wall}, 2)
	v := &p.Views[0]
	v.Width, v.Height = 32, 32
	v.Proj = gfx.PerspectiveReverseZ(1, 1, .1)
	v.View = mgl32.LookAtV(mgl32.Vec3{0, 4, 2}, mgl32.Vec3{0, 0, -1}, mgl32.Vec3{0, 1, 0})
	p.Environment = gfx.Environment{NoBloom: true, NoAO: true, NoContactShadows: true}
	p.Sun = gfx.DirectionalLight{}
	toWall := gfx.Light{Type: gfx.LightRect, Position: mgl32.Vec3{0, 1.5, -1.5}, Direction: mgl32.Vec3{0, 0, -1},
		Color: mgl32.Vec3{1, 1, 1}, Intensity: 8, Range: 6, Width: 3, Height: 1}
	floorLight := func(l gfx.Light) int {
		t.Helper()
		scene, err := dynamicgi.NewScene(gfx.IrradianceVolume{Min: mgl32.Vec3{-3, .3, -2.5}, Max: mgl32.Vec3{3, 2, 1}, Res: [3]int{3, 2, 3}}, 64, 1)
		if err != nil {
			t.Fatal(err)
		}
		p.Lights = []gfx.Light{l}
		if left, err := scene.Update(p, src, 18); err != nil || left != 0 {
			t.Fatal(left, err)
		}
		// Draw with the light's bounce alone.
		p.Lights = nil
		p.Environment.Irradiance = scene.Volume()
		defer func() { p.Environment.Irradiance = nil }()
		at := softwareView(t, r, p)
		sum := 0
		for x := 8; x < 24; x++ {
			sum += luma(at(x, 24))
		}
		return sum
	}
	up := toWall
	up.Direction = mgl32.Vec3{0, 1, 0}
	bounce, away := floorLight(toWall), floorLight(up)
	t.Logf("floor row: lit by the wall's bounce %d, by a light facing the open sky %d", bounce, away)
	if bounce < 16*20 || bounce < 2*away+16*10 {
		t.Errorf("floor lit by the wall's bounce %d, by a light facing the open sky %d", bounce, away)
	}
}
