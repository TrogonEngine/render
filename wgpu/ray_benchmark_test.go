//go:build trogon_rayquery && !rust && !(js && wasm)

package wgpu

import (
	"errors"
	"testing"

	"github.com/trogonengine/core/contracts/gfx"
)

// BenchmarkRaySceneUpdate measures a completed scene replacement including
// uploads, GPU work and retirement. The per-update wait deliberately prevents
// a faster enqueue from hiding unfinished builds. Rendering is excluded.
func BenchmarkRaySceneUpdate(b *testing.B) {
	if testBackend() != gfx.BackendVulkan {
		b.Skip("set GOD3_GFX_BACKEND=vulkan for native ray queries")
	}
	d := openTest(b)
	defer func() {
		if err := d.Close(); err != nil {
			b.Error(err)
		}
	}()
	layout, err := d.CreateRayLayout()
	if errors.Is(err, gfx.ErrUnsupported) {
		b.Skip(err)
	}
	if err != nil {
		b.Fatal(err)
	}
	defer func() {
		if err := d.Release(layout.Resource()); err != nil {
			b.Error(err)
		}
	}()

	// Eight distinct 32x32 patches, 16,384 triangles total. Precompute both
	// frames so the two build paths receive identical inputs every iteration.
	const patches = 8
	var base [patches]gfx.RayGeometry
	var initial [patches]gfx.RayInstance
	var reuse [patches]uint32
	for i := range base {
		base[i] = rayGrid(float32(i + 1))
		initial[i] = gfx.RayInstance{
			Geometry: uint32(i), CustomData: uint32(i),
			Transform: [12]float32{1, 0, 0, float32(i * 36), 0, 1, 0, 0, 0, 0, 1, 0},
		}
		reuse[i] = uint32(i + 1)
	}
	for _, motion := range []string{"Rigid", "OnePose"} {
		full := [2][patches]gfx.RayGeometry{base, base}
		instances := [2][patches]gfx.RayInstance{initial, initial}
		var delta [2][patches]gfx.RayGeometry
		if motion == "Rigid" {
			for i := range initial {
				instances[1][i].Transform[11] = float32(i+1) * .25
			}
		} else {
			full[1][0] = rayGrid(-1)
			delta[0][0], delta[1][0] = base[0], full[1][0]
		}
		for _, method := range []string{"Full", "Cached"} {
			b.Run(motion+"/"+method, func(b *testing.B) {
				group, err := d.CreateRayGroup(layout, base[:], initial[:])
				if err != nil {
					b.Fatal(err)
				}
				defer func() {
					if err := d.Release(group.Resource()); err != nil {
						b.Error(err)
					}
				}()
				if err := d.dev.WaitIdle(); err != nil {
					b.Fatal(err)
				}
				b.ReportAllocs()
				frame := 0
				for b.Loop() {
					frame ^= 1
					var next gfx.BindGroupID
					if method == "Cached" {
						next, err = d.CreateRayGroupCached(layout, delta[frame][:], instances[frame][:], group, reuse[:])
					} else {
						next, err = d.CreateRayGroup(layout, full[frame][:], instances[frame][:])
					}
					if err != nil {
						b.Fatal(err)
					}
					old := group
					group = next
					if err := d.Release(old.Resource()); err != nil {
						b.Fatal(err)
					}
					if err := d.dev.WaitIdle(); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}

func rayGrid(bend float32) gfx.RayGeometry {
	const n = 32
	vertex := func(x, y int) [3]float32 {
		return [3]float32{float32(x), float32(y), bend * float32(x*y) / (n * n)}
	}
	v := make([][3]float32, 0, n*n*6)
	for y := range n {
		for x := range n {
			a, b := vertex(x, y), vertex(x+1, y)
			c, d := vertex(x+1, y+1), vertex(x, y+1)
			v = append(v, a, b, c, a, c, d)
		}
	}
	return gfx.RayGeometry{Vertices: v}
}
