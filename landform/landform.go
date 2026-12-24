// Package landform builds deterministic terrain detail in metres.
package landform

import (
	"errors"
	"math"
	"math/rand/v2"
)

// Erode redistributes loose material above the repose slope (rise / run).
// Every pass uses the previous height field. Each undirected edge is
// visited once. The outer sample ring stays fixed for stitched borders.
func Erode(heights []float32, cols int, spacing, slope float32, passes int) error {
	if cols < 3 || len(heights)%cols != 0 || len(heights)/cols < 3 || !(spacing > 0 && slope >= 0 && spacing*slope < math.MaxFloat32) || passes < 0 || passes > 256 {
		return errors.New("landform: invalid erosion field")
	}
	for _, v := range heights {
		if !(v > -1e10 && v < 1e10) {
			return errors.New("landform: invalid elevation")
		}
	}
	if passes == 0 {
		return nil
	}
	delta := make([]float32, len(heights))
	rows := len(heights) / cols
	talus := spacing * slope
	for range passes {
		clear(delta)
		for row := 1; row < rows-1; row++ {
			for col := 1; col < cols-1; col++ {
				i := row*cols + col
				for _, edge := range [...]struct {
					dx, dz int
					limit  float32
				}{{1, 0, talus}, {0, 1, talus}, {1, 1, talus * math.Sqrt2}, {-1, 1, talus * math.Sqrt2}} {
					if col+edge.dx <= 0 || col+edge.dx >= cols-1 || row+edge.dz >= rows-1 {
						continue
					}
					j := i + edge.dx + edge.dz*cols
					drop := heights[i] - heights[j]
					// The sum of eight simultaneous transfers cannot exceed
					// half the maximum difference from this sample.
					flux := (max(0, drop-edge.limit) + min(0, drop+edge.limit)) * .0625
					delta[i] -= flux
					delta[j] += flux
				}
			}
		}
		for i, d := range delta {
			heights[i] += d
		}
	}
	return nil
}

// Scatter describes a jittered lattice. Cell size and elevations are
// metres. MinUp is the smallest accepted normal Y. Density is in [0,1].
type Scatter struct {
	Seed                                       uint64
	Size, MinHeight, MaxHeight, MinUp, Density float32
	Divisions                                  int
}
type Site struct {
	X, Y, Z, Up, Yaw, Variation float32
}

// Cell samples heights in absolute coordinates and emits local XZ positions.
// No shared RNG or neighbouring cell state is required. Adjacent candidates
// stay at least 24 percent of a spacing apart across cell boundaries.
func (s Scatter) Cell(cx, cz int64, height func(x, z float32) float32, emit func(Site)) error {
	if !(s.Size > 0 && s.Size < 1e6 && s.MinHeight <= s.MaxHeight && s.MinUp >= 0 && s.MinUp <= 1 && s.Density >= 0 && s.Density <= 1) || s.Divisions < 1 || s.Divisions > 1024 || height == nil || emit == nil {
		return errors.New("landform: invalid scatter")
	}
	rng := rand.New(rand.NewPCG(uint64(cx)^s.Seed, uint64(cz)+s.Seed*31))
	step := s.Size / float32(s.Divisions)
	d := step * .18
	for j := range s.Divisions {
		for i := range s.Divisions {
			a, b, draw, yaw, variation := rng.Float32(), rng.Float32(), rng.Float32(), rng.Float32(), rng.Float32()
			if draw >= s.Density {
				continue
			}
			x, z := (float32(i)+.12+a*.76)*step, (float32(j)+.12+b*.76)*step
			px, pz := float32(cx)*s.Size+x, float32(cz)*s.Size+z
			y := height(px, pz)
			if !(y >= s.MinHeight && y <= s.MaxHeight) {
				continue
			}
			dx, dz := height(px+d, pz)-height(px-d, pz), height(px, pz+d)-height(px, pz-d)
			up := 2 * d / float32(math.Sqrt(float64(dx*dx+dz*dz+4*d*d)))
			if up >= s.MinUp {
				emit(Site{x, y, z, up, yaw * 2 * math.Pi, variation})
			}
		}
	}
	return nil
}
