// Package dynamicgi updates diffuse irradiance from frame meshes on the GPU
// or CPU. Grid also supports inexpensive, hand-authored lighting proxies.
package dynamicgi

import (
	"fmt"
	"math"
	"slices"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// Surface is an opaque two-sided parallelogram with corners Center ± U ± V.
// For a solid sphere set Radius > 0 and leave U and V zero.
// Albedo is linear RGB reflectance in [0,1]. Emission is outgoing radiance.
// A black, non-emissive surface only blocks light.
type Surface struct {
	Center, U, V     mgl32.Vec3
	Radius           float32
	Albedo, Emission mgl32.Vec3
}

type coefficients = [4][3]float32

// Grid is owned by one updater. Published volumes remain immutable even if
// rendering an earlier frame overlaps the next update.
type Grid struct {
	base          []coefficients
	current       *gfx.IrradianceVolume
	dirs          []mgl32.Vec3
	faces         []face
	lights        []emitter
	next, pending int
}

// New copies the grid and optional baked coefficients. The baked contribution
// remains constant. Do not bake the dynamic lights into that contribution.
// rays is the number of deterministic directions per probe, from 8 to 4096.
func New(grid gfx.IrradianceVolume, rays int) (*Grid, error) {
	if rays < 8 || rays > 4096 {
		return nil, fmt.Errorf("dynamicgi: expected 8 to 4096 rays per probe")
	}
	n := 1
	for axis, count := range grid.Res {
		extent := grid.Max[axis] - grid.Min[axis]
		if !finite(extent) || extent < 0 || (extent == 0 && count > 1) || count < 1 || count > gfx.MaxIrradianceProbes/n {
			return nil, fmt.Errorf("dynamicgi: invalid grid axis %d", axis)
		}
		n *= count
	}
	if grid.SH == nil {
		grid.SH = make([]coefficients, n)
	} else {
		if len(grid.SH) != n {
			return nil, fmt.Errorf("dynamicgi: expected %d baked probes", n)
		}
		for i, c := range grid.SH {
			if !validCoefficients(c) {
				return nil, fmt.Errorf("dynamicgi: invalid baked probe %d", i)
			}
		}
		grid.SH = slices.Clone(grid.SH)
	}
	// A spherical Fibonacci lattice stays fixed between frames to avoid
	// temporal noise when neither the light nor the geometry is moving.
	dirs := make([]mgl32.Vec3, rays)
	for i := range dirs {
		y := 1 - (2*float64(i)+1)/float64(rays)
		r := math.Sqrt(1 - y*y)
		s, c := math.Sincos(float64(i) * math.Pi * (3 - math.Sqrt(5)))
		dirs[i] = mgl32.Vec3{float32(r * c), float32(y), float32(r * s)}
	}
	return &Grid{base: grid.SH, current: &grid, dirs: dirs}, nil
}

// Volume returns the latest immutable snapshot for gfx.Environment.Irradiance.
// Before the first update it contains only the base lighting.
func (g *Grid) Volume() *gfx.IrradianceVolume { return g.current }

// Update refreshes at most budget probes in round-robin order. Pass the
// complete current lists on each call. Changes invalidate the entire grid
// but never restart the cursor. The return value is the number of probes
// still to refresh if these inputs stay fixed. Rejected updates publish nothing.
func (g *Grid) Update(surfaces []Surface, lights []gfx.Light, budget int) (int, error) {
	if budget < 1 {
		return g.pending, fmt.Errorf("dynamicgi: probe budget must be positive")
	}
	changed := len(g.faces) != len(surfaces) || len(g.lights) != len(lights)
	if !changed {
		for i, s := range surfaces {
			if s != g.faces[i].Surface {
				changed = true
				break
			}
		}
		for i, l := range lights {
			if l != g.lights[i].Light {
				changed = true
				break
			}
		}
	}
	pending := g.pending
	faces, lamps := g.faces, g.lights
	if changed {
		var err error
		faces, lamps, err = prepare(surfaces, lights)
		if err != nil {
			return g.pending, err
		}
		pending = len(g.base)
	}
	if pending == 0 {
		return 0, nil
	}
	v := *g.current
	v.SH = slices.Clone(v.SH)
	next := g.next
	for range min(pending, budget) {
		at := probe(&v, next)
		c := project(at, g.base[next], g.dirs, faces, lamps)
		if !validCoefficients(c) {
			return g.pending, fmt.Errorf("dynamicgi: non-finite lighting at probe %d", next)
		}
		v.SH[next] = c
		next = (next + 1) % len(g.base)
		pending--
	}
	v.Version++
	g.faces, g.lights, g.next, g.pending, g.current = faces, lamps, next, pending, &v
	return pending, nil
}

func finite(x float32) bool { return x >= -math.MaxFloat32 && x <= math.MaxFloat32 }

func validCoefficients(c coefficients) bool {
	for _, v := range c {
		if !valid(v) {
			return false
		}
	}
	return true
}

func valid(v mgl32.Vec3) bool { return finite(v[0]) && finite(v[1]) && finite(v[2]) }
