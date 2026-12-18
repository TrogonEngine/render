package render

import (
	"math"
	"slices"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

func TestBroadleafTree(t *testing.T) {
	for seed := range uint64(12) {
		boughs := 7 + int(seed%3)
		build := func(detail bool) *BroadleafModel {
			m, err := BroadleafTree(seed, boughs, .33, detail)
			if err != nil {
				t.Fatal(err)
			}
			if len(m.BranchTips) != 4*boughs || len(m.LeafLight)*12 != len(m.Leaves.Vertices) {
				t.Fatal("missing cluster data")
			}
			if !(slices.Min(m.LeafLight) > 0 && slices.Max(m.LeafLight) <= 1 && slices.Max(m.LeafLight)-slices.Min(m.LeafLight) > .15) {
				t.Fatal("lost sky visibility variation")
			}
			for _, mesh := range []*gfx.MeshData{&m.Wood, &m.Leaves} {
				pos := func(i uint32) mgl32.Vec3 { return mgl32.Vec3(mesh.Vertices[12*i : 12*i+3]) }
				for j := 0; j < len(mesh.Vertices); j += 12 {
					v := mesh.Vertices[j:][:12]
					n, tan := mgl32.Vec3(v[3:6]), mgl32.Vec3(v[8:11])
					if !(math.Abs(float64(n.Len()-1)) < 1e-4 && math.Abs(float64(tan.Len()-1)) < 1e-4 && math.Abs(float64(n.Dot(tan))) < 1e-4) {
						t.Fatal("invalid tangent frame", seed, mesh.Label, j)
					}
					if mesh == &m.Leaves && !(v[6] >= 0 && v[6] <= 1 && v[7] >= 0 && v[7] <= 1) {
						t.Fatal("invalid leaf coordinates")
					}
				}
				for j := 0; j < len(mesh.Indices); j += 3 {
					a, b, c := pos(mesh.Indices[j]), pos(mesh.Indices[j+1]), pos(mesh.Indices[j+2])
					if !(b.Sub(a).Cross(c.Sub(a)).LenSqr() > 1e-18) {
						t.Fatal("collapsed triangle", seed, mesh.Label, j)
					}
				}
			}
			return m
		}
		near, far := build(true), build(false)
		if !slices.Equal(near.BranchTips, far.BranchTips) {
			t.Fatal("twig attachment moved between levels")
		}
		for i, p := range near.BranchTips {
			for spray := range 4 {
				base := 12 * ((4*i+spray)*9 + 1)
				if p != mgl32.Vec3(near.Leaves.Vertices[base:base+3]) || near.Leaves.Vertices[base+7] != 0 {
					t.Fatal("disconnected leaf root", seed, i)
				}
			}
		}
		if len(near.Wood.Indices)+len(near.Leaves.Indices) > 3000*3 || len(far.Wood.Indices)+len(far.Leaves.Indices) > 450*3 {
			t.Fatal("tree budget exceeded")
		}
		again, _ := BroadleafTree(seed, boughs, .33, true)
		if !slices.Equal(near.Wood.Vertices, again.Wood.Vertices) || !slices.Equal(near.Leaves.Vertices, again.Leaves.Vertices) || !slices.Equal(near.LeafLight, again.LeafLight) {
			t.Fatal("unstable tree")
		}
	}
}

func TestBroadleafLimits(t *testing.T) {
	for _, n := range []int{-1, 3, 17} {
		if _, err := BroadleafTree(3, n, .3, true); err == nil {
			t.Fatal("unbounded branch count")
		}
	}
	for _, w := range []float32{0, .65, float32(math.NaN())} {
		if _, err := BroadleafTree(3, 7, w, false); err == nil {
			t.Fatal("invalid spread")
		}
	}
}
