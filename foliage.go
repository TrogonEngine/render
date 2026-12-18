package render

import (
	"fmt"
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// ClusterFoliage groups a cell's crowns into distant stand-ins. Pass only
// vegetation with a centred pivot and a uniform scale representing crown
// radius. The replacement mesh should also have unit radius and its pivot
// at the centre. The result is visual only, without per-tree picking IDs.
//
// This CPU step is safe on a loading worker. The group order follows the
// first input in each occupied grid box, independent of map iteration.
func ClusterFoliage(crowns []gfx.Instance, spacing float32, mesh gfx.MeshID, material gfx.MaterialID) ([]gfx.Instance, error) {
	if !(spacing > 0 && spacing <= math.MaxFloat32) {
		return nil, fmt.Errorf("render: invalid foliage spacing")
	}
	type group struct {
		lo, hi mgl32.Vec3
		sum    mgl32.Vec4
		count  int
	}
	var groups []group
	slots := make(map[[3]int32]int)
	for i := range crowns {
		in := &crowns[i]
		center := in.Transform.Col(3).Vec3()
		radius := maxScale(in.Transform)
		if in.Palette != 0 || !(radius > 0 && radius <= math.MaxFloat32/4) {
			return nil, fmt.Errorf("render: invalid crown scale or palette at %d", i)
		}
		var key [3]int32
		for axis, x := range center {
			k := math.Floor(float64(x) / float64(spacing))
			if !(k >= math.MinInt32 && k <= math.MaxInt32 && x >= -math.MaxFloat32/4 && x <= math.MaxFloat32/4) {
				return nil, fmt.Errorf("render: invalid crown position at %d", i)
			}
			key[axis] = int32(k)
		}
		slot, ok := slots[key]
		if !ok {
			slot = len(groups)
			slots[key] = slot
			groups = append(groups, group{lo: center, hi: center})
		}
		g := &groups[slot]
		for j, x := range center {
			g.lo[j] = min(g.lo[j], x-radius)
			g.hi[j] = max(g.hi[j], x+radius)
		}
		g.sum = g.sum.Add(in.Color)
		g.count++
	}
	out := make([]gfx.Instance, len(groups))
	for i := range groups {
		g := &groups[i]
		c := g.lo.Add(g.hi).Mul(.5)
		span := g.hi.Sub(g.lo)
		size := max(span[0], span[1], span[2]) * .5
		t := mgl32.Translate3D(c[0], c[1], c[2]).Mul4(mgl32.Scale3D(size, size, size))
		out[i] = gfx.Instance{Mesh: mesh, Material: material, Transform: t, Color: g.sum.Mul(1 / float32(g.count))}
	}
	return out, nil
}
