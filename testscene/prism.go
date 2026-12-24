package testscene

import (
	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// PrismMesh is a closed glass wedge with a flat front at z=0 and back
// at z=0.6*(x-1). Both x and y span [-1,1]. Each face has a separate normal.
func PrismMesh() *gfx.MeshData {
	b := meshBuilder{gfx.MeshData{Label: "prism"}}
	face := func(p ...mgl32.Vec3) {
		n := p[1].Sub(p[0]).Cross(p[2].Sub(p[0])).Normalize()
		base := b.vertex(p[0], n)
		for i := 1; i < len(p); i++ {
			k := b.vertex(p[i], n)
			if i >= 2 {
				b.m.Indices = append(b.m.Indices, base, k-1, k)
			}
		}
	}
	a, bottom, c := mgl32.Vec3{-1, -1, 0}, mgl32.Vec3{1, -1, 0}, mgl32.Vec3{-1, -1, -1.2}
	up := mgl32.Vec3{0, 2, 0}
	d, top, f := a.Add(up), bottom.Add(up), c.Add(up)
	face(a, bottom, top, d)
	face(c, a, d, f)
	face(bottom, c, f, top)
	face(a, c, bottom)
	face(d, top, f)
	return &b.m
}
