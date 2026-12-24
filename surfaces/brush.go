package surfaces

import (
	"fmt"
	"math"
	"math/rand/v2"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// Brush scatters instances on a circular XZ footprint. Save the strokes
// with their seeds to re-create a patch without serializing GPU handles.
type Brush struct {
	Center                     mgl32.Vec2
	Radius, MinScale, MaxScale float32
	// MinSpacing in metres and MinUp (normal Y) reject crowded or steep
	// candidates within this stroke. Zero disables each filter.
	MinSpacing, MinUp float32
	Count             int
	Seed              uint64
}

// Scatter places the local origin at the root of each prop. The caller can
// reject unsuitable ground (e.g. submerged or steep terrain).
func (b Brush) Scatter(prop gfx.Instance, ground func(x, z float32) (float32, bool)) ([]gfx.Instance, error) {
	if !(b.Center.LenSqr() < 1e18 && b.Radius > 0 && b.Radius < 1e6 && b.MinScale > 0 && b.MinScale <= b.MaxScale && b.MaxScale < 1e5 && b.MinUp >= 0 && b.MinUp <= 1 && (b.MinSpacing == 0 || b.MinSpacing >= 1e-5 && b.MinSpacing <= 1e6)) || b.Count < 0 || b.Count > 1<<20 || ground == nil {
		return nil, fmt.Errorf("invalid brush")
	}
	rng := rand.New(rand.NewPCG(b.Seed, 39))
	out := make([]gfx.Instance, 0, b.Count)
	type tile [2]int64
	slots := make(map[tile][]mgl32.Vec2)
candidate:
	for range b.Count {
		sn, cs := math.Sincos(2 * math.Pi * rng.Float64())
		radius := b.Radius * float32(math.Sqrt(rng.Float64()))
		x, z := b.Center[0]+float32(cs)*radius, b.Center[1]+float32(sn)*radius
		scale := b.MinScale + (b.MaxScale-b.MinScale)*rng.Float32()
		yaw := rng.Float32() * 2 * math.Pi
		y, ok := ground(x, z)
		if !ok {
			continue
		}
		if !(y > -1e9 && y < 1e9) {
			return nil, fmt.Errorf("invalid ground height")
		}
		if b.MinUp > 0 {
			const delta = .25
			a, ok1 := ground(x-delta, z)
			b1, ok2 := ground(x+delta, z)
			c, ok3 := ground(x, z-delta)
			d, ok4 := ground(x, z+delta)
			if !ok1 || !ok2 || !ok3 || !ok4 {
				continue
			}
			dx, dz := (b1-a)/(2*delta), (d-c)/(2*delta)
			if !(b.MinUp*b.MinUp*(1+dx*dx+dz*dz) <= 1) {
				continue
			}
		}
		if b.MinSpacing > 0 {
			k := tile{int64(math.Floor(float64(x) / float64(b.MinSpacing))), int64(math.Floor(float64(z) / float64(b.MinSpacing)))}
			pos := mgl32.Vec2{x, z}
			for i := k[0] - 1; i <= k[0]+1; i++ {
				for j := k[1] - 1; j <= k[1]+1; j++ {
					for _, v := range slots[tile{i, j}] {
						if v.Sub(pos).LenSqr() < b.MinSpacing*b.MinSpacing {
							continue candidate
						}
					}
				}
			}
			slots[k] = append(slots[k], pos)
		}
		inst := prop
		inst.Transform = mgl32.Translate3D(x, y, z).Mul4(mgl32.HomogRotate3DY(yaw)).Mul4(mgl32.Scale3D(scale, scale, scale)).Mul4(prop.Transform)
		out = append(out, inst)
	}
	return out, nil
}

// Take the strongest contact so overlapping actors cannot double the load.
func footBend(root mgl32.Vec2, feet []mgl32.Vec2, radius float32) (bend mgl32.Vec2, strength float32) {
	for _, foot := range feet {
		d := root.Sub(foot)
		if radius <= 0 || d.LenSqr() >= radius*radius {
			continue
		}
		f := 1 - d.Len()/radius
		f = f * f * (3 - 2*f)
		if f > strength {
			strength = f
			if d.LenSqr() < 1e-10 {
				d = mgl32.Vec2{1, 0}
			}
			bend = d.Normalize().Mul(strength)
		}
	}
	return bend, strength
}

// AppendGrass bends local +Y away from nearby feet. A copy per view frame
// lets the original blades spring back when actors leave the patch.
func AppendGrass(p *gfx.FramePacket, patch []gfx.Instance, feet []mgl32.Vec2, radius float32) {
	for _, v := range patch {
		root := mgl32.Vec2{v.Transform[12], v.Transform[14]}
		bend, strength := footBend(root, feet, radius)
		h := v.Transform[5]
		v.Transform[4] += h * bend[0]
		v.Transform[6] += h * bend[1]
		v.Transform[5] *= 1 - .8*strength
		p.Instances = append(p.Instances, v)
	}
}
