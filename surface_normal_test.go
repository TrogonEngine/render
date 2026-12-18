package render

import (
	"os"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/wgpu"
)

// The triangle lies in XY. Scaling Z changes its authored shading normal
// without moving a single vertex. Compare against a baked unit-scale mesh.
func TestSurfaceNormalScale(t *testing.T) {
	backend := gfx.Backend(os.Getenv("GOD3_GFX_BACKEND"))
	if backend == "" {
		backend = gfx.BackendSoftware
	}
	dev, err := wgpu.Open(wgpu.Config{Backend: backend})
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	r, err := New(dev, Config{ShadowSize: 64, ProbeSize: 16})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	if err := r.cache.Prewarm(mirrorKey(depthKey(false)), mirrorKey(r.defMat.lit)); err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{0}, 1)
	p.Environment.NoBloom = true
	p.Sun.Direction = mgl32.Vec3{0, 0, -1}
	draw := func(z float32) int {
		t.Helper()
		tri := cube()
		if z < 0 {
			// The mirrored pipeline culls the opposite winding. The
			// local face must agree with its negative-Z shading normal.
			tri.Indices[1], tri.Indices[2] = tri.Indices[2], tri.Indices[1]
		}
		local := mgl32.Vec3{.6, 0, .8 * z}.Normalize()
		for i := 3; i < len(tri.Vertices); i += 6 {
			copy(tri.Vertices[i:], local[:])
		}
		mesh, err := r.CreateMesh(tri)
		if err != nil {
			t.Fatal(err)
		}
		p.Instances[0].Mesh = mesh
		p.Instances[0].Transform = mgl32.Translate3D(-.5, -.5, -1).Mul4(mgl32.Scale3D(1, 1, z))
		p.Frame++
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
		var pixels [64 * 32 * 4]byte
		if err := r.ReadView(0, pixels[:]); err != nil {
			t.Fatal(err)
		}
		return int(pixels[(23*64+25)*4])
	}
	base := draw(1)
	if base < 80 {
		t.Fatal("missing lit triangle", base)
	}
	for _, scale := range []float32{.25, -.25} {
		if got := draw(scale); got < base-1 || got > base+1 {
			t.Errorf("scale %v changed lighting from %d to %d", scale, base, got)
		}
	}
}
