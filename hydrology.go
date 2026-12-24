package render

import (
	"errors"
	"math"
	"slices"

	"github.com/go-gl/mathgl/mgl32"
)

// Storm is a local addition to the background forecast in packet XZ.
// Move Center between ticks. Overlapping cells use the strongest value.
type Storm struct {
	Center                    mgl32.Vec2
	Radius, Cover, Rain, Snow float32
}

func checkStorms(storms []Storm) error {
	if len(storms) > 4 {
		return errors.New("render: at most four storm cells")
	}
	for _, s := range storms {
		if !finite(s.Center[:]...) || !(s.Radius >= .1 && s.Radius <= 1e6 && min(s.Rain, s.Snow, s.Cover) >= 0 && max(s.Rain, s.Snow, s.Cover) <= 1) {
			return errors.New("render: invalid storm")
		}
	}
	return nil
}

// At applies the smooth, radial storm footprint at a ground sample.
func (f Forecast) At(x, z float32, storms []Storm) Forecast {
	for _, s := range storms {
		d := mgl32.Vec2{x, z}.Sub(s.Center).Len() / s.Radius
		w := min(1, max(0, (1-d)/.75))
		w *= w * (3 - 2*w)
		f.Storm = max(f.Storm, w*s.Cover)
		f.Rain = max(f.Rain, w*s.Rain)
		f.Snow = max(f.Snow, w*s.Snow)
	}
	return f
}

// WaterCell contains a terrain sample and the state of a shallow column.
// Depth and Snow are liquid-equivalent metres. Flux carries m²/s through
// the positive X and Z faces, and Velocity the metres per second it had there
// during the last step. Exposure is the fraction of precipitation
// reaching the ground. Preserve all fields for deterministic checkpoints.
type WaterCell struct {
	Bed, Depth, Snow, Exposure float32
	Wetness, Foam              float32
	Flux, Velocity             mgl32.Vec2
	Blocked                    [2]bool // impermeable +X, +Z faces
}

// Catchment is a closed square grid. Min is the centre of the first cell
// in packet XZ. Shift Min on a render-origin change, keeping the cells.
type Catchment struct {
	Min     mgl32.Vec2
	n       int
	spacing float32
	cells   []WaterCell
	work    []flowStep
}

type flowStep struct {
	rain, snow, scale, water, foam, churn float32
	previous                              mgl32.Vec2
}

// NewCatchment copies a row-major grid, with X varying first.
func NewCatchment(minimum mgl32.Vec2, spacing float32, side int, initial []WaterCell) (*Catchment, error) {
	if side < 2 || side > 512 || len(initial) != side*side || !(spacing >= .1 && spacing <= 1000) || !finite(minimum[:]...) {
		return nil, errors.New("render: invalid catchment grid")
	}
	for i, c := range initial {
		if !(mgl32.Abs(c.Bed) < 1e6 && c.Depth >= 0 && c.Depth <= 1e4 && c.Snow >= 0 && c.Snow <= 1e4 && min(c.Wetness, c.Foam, c.Exposure) >= 0 && max(c.Wetness, c.Foam, c.Exposure) <= 1 && c.Flux.LenSqr() < 1e12 && c.Velocity.LenSqr() < 1e12) ||
			(i%side == side-1 || c.Blocked[0]) && (c.Flux[0] != 0 || c.Velocity[0] != 0) || (i >= side*(side-1) || c.Blocked[1]) && (c.Flux[1] != 0 || c.Velocity[1] != 0) {
			return nil, errors.New("render: invalid water column or open boundary")
		}
	}
	return &Catchment{minimum, side, spacing, slices.Clone(initial), make([]flowStep, len(initial))}, nil
}

// Snapshot copies terrain and solver state for a checkpoint.
func (h *Catchment) Snapshot() []WaterCell { return slices.Clone(h.cells) }

// SetBarrier closes or opens a straight interior line of cell faces. Endpoints
// are grid corners in [0,side]. For example (0,3) to (side,3) separates rows
// 2 and 3. Closing stops the current immediately without removing any water.
func (h *Catchment) SetBarrier(x0, z0, x1, z1 int, closed bool) error {
	if min(x0, z0, x1, z1) < 0 || max(x0, z0, x1, z1) > h.n || (x0 == x1) == (z0 == z1) {
		return errors.New("render: expected an axis-aligned line of cell faces")
	}
	axis, line, a, b := 0, x0, z0, z1
	if z0 == z1 {
		axis, line, a, b = 1, z0, x0, x1
	}
	if line == 0 || line == h.n {
		return errors.New("render: outer catchment boundaries are always closed")
	}
	for k := min(a, b); k < max(a, b); k++ {
		i := k*h.n + line - 1
		if axis == 1 {
			i = (line-1)*h.n + k
		}
		c := &h.cells[i]
		c.Blocked[axis] = closed
		if closed {
			c.Flux[axis], c.Velocity[axis] = 0, 0
		}
	}
	return nil
}

// Pour adds a local impulse in metres of water, including splashes.
func (h *Catchment) Pour(x, z int, depth float32) error {
	if x < 0 || z < 0 || x >= h.n || z >= h.n || !(depth >= 0 && depth+h.cells[z*h.n+x].Depth <= 1e4) {
		return errors.New("render: invalid pour")
	}
	h.cells[z*h.n+x].Depth += depth
	return nil
}

// Step integrates rainfall, melt, evaporation and inertial shallow flow.
// Full precipitation supplies 1 mm/s. Drying is in metres/s. Use zero
// drying for a closed tank. A tick may span up to one second.
func (h *Catchment) Step(dt float32, f Forecast, storms []Storm, drying float32) error {
	if h.n < 2 || !(dt >= 0 && dt <= 1 && drying >= 0 && drying <= 1 && mgl32.Abs(f.Temperature) < 1000 && min(f.Rain, f.Snow) >= 0 && max(f.Rain, f.Snow) <= 1) || !finite(h.Min[:]...) {
		return errors.New("render: invalid hydrology tick")
	}
	if err := checkStorms(storms); err != nil {
		return err
	}
	if dt == 0 {
		return nil
	}
	for i, c := range h.cells {
		a := f.At(h.Min[0]+float32(i%h.n)*h.spacing, h.Min[1]+float32(i/h.n)*h.spacing, storms)
		h.work[i] = flowStep{rain: a.Rain * c.Exposure, snow: a.Snow * c.Exposure}
	}
	// Limit the gravity wave Courant number. A second limiter below
	// enforces positivity even at a dry step or a steep waterfall.
	for dt > 0 {
		deepest, top := float32(0), float32(math.Inf(-1))
		for _, c := range h.cells {
			deepest = max(deepest, c.Depth)
			if c.Depth > .002 {
				top = max(top, c.Bed+c.Depth)
			}
		}
		step := min(dt, 1.0/30, .4*h.spacing/float32(math.Sqrt(9.81*float64(deepest+.001))))
		h.flow(step, max(0, f.Temperature)*.00002, drying, top)
		dt -= step
	}
	return nil
}

func (h *Catchment) flow(dt, meltRate, drying, top float32) {
	a, w, n := h.cells, h.work, h.n
	r := dt / h.spacing
	for i := range a {
		c := &a[i]
		c.Snow += dt * .001 * w[i].snow
		melt := min(c.Snow, meltRate*dt)
		c.Snow -= melt
		c.Depth = max(0, c.Depth+dt*(.001*w[i].rain-drying)+melt)
		w[i].water, w[i].foam, w[i].churn, w[i].scale = c.Depth, c.Depth*c.Foam, 0, 0
		w[i].previous = c.Flux
	}
	// Each face belongs to just one column. Reconstruct the water above
	// the higher bed, so still water cannot flow up a dry bank.
	for i, c := range a {
		for axis, stride := range [2]int{1, n} {
			if c.Blocked[axis] || axis == 0 && i%n == n-1 || i+stride >= len(a) {
				continue
			}
			j := i + stride
			b := a[j]
			head := flowDepth(c, b)
			q, thickness := float32(0), max(.002, head)
			if head > 0 {
				slope := c.Bed - b.Bed + (c.Depth - b.Depth)
				// Dampen grid-scale oscillations behind a sudden release by
				// diffusing momentum along the flow axis. Use the previous
				// substep for both neighbours so traversal order is irrelevant.
				var back float32
				if axis == 0 && i%n > 0 || axis == 1 && i >= n {
					back = w[i-stride].previous[axis]
				}
				diffusion := .32 * r * float32(math.Sqrt(9.81*float64(head)))
				momentum := c.Flux[axis] + diffusion*(back+w[j].previous[axis]-2*c.Flux[axis])
				q = (momentum + 9.81*r*head*slope) / (1 + dt*(.45+.04/max(.001, head)))
			}
			// Divide by the water this step moves: the columns may be almost
			// empty after it.
			a[i].Flux[axis], a[i].Velocity[axis] = q, q/thickness
			w[i].scale += max(0, q) * r
			w[j].scale += max(0, -q) * r
		}
	}
	for i, c := range a {
		if w[i].scale > c.Depth {
			w[i].scale = c.Depth / w[i].scale
		} else {
			w[i].scale = 1
		}
	}
	for i, c := range a {
		for axis, q := range c.Flux {
			if q == 0 {
				continue
			}
			j := i + 1
			if axis == 1 {
				j = i + n
			}
			from, to := i, j
			if q < 0 {
				from, to = j, i
			}
			q *= w[from].scale
			a[i].Flux[axis] = q
			// The solver keeps momentum when a column drains, so also hold the
			// speed to that of a fall from the highest water.
			fastest := float32(math.Sqrt(19.62 * float64(max(0, top-min(a[i].Bed, a[j].Bed)))))
			a[i].Velocity[axis] = min(fastest, max(-fastest, a[i].Velocity[axis]*w[from].scale))
			volume := mgl32.Abs(q) * r
			froth := volume * a[from].Foam
			w[from].water -= volume
			w[to].water += volume
			w[from].foam -= froth
			w[to].foam += froth
			if min(a[from].Depth, a[to].Depth) < .18 {
				w[to].churn += volume
				w[from].churn += volume * .5
			} else {
				// Aerate the receiving column of a steep advancing front.
				drop := (a[from].Bed - a[to].Bed) + (a[from].Depth - a[to].Depth)
				w[to].churn += volume * min(1, max(0, drop/h.spacing-.16))
			}
		}
	}
	for i := range a {
		c := &a[i]
		c.Depth = max(0, w[i].water)
		c.Wetness = max(min(1, c.Depth*3000), max(0, c.Wetness-dt*(drying*1000+.005)))
		c.Foam = 0
		if c.Depth > .002 {
			c.Foam = min(1, max(0, w[i].foam/(1+.8*dt)+.65*w[i].churn)/c.Depth)
		}
	}
}

// Current returns horizontal water velocity in metres per second. Within a
// column, interpolate each component between its two faces. This preserves
// zero normal flow at a barrier. Dry and out-of-grid points return zero.
func (h *Catchment) Current(x, z float32) mgl32.Vec2 {
	x, z = (x-h.Min[0])/h.spacing, (z-h.Min[1])/h.spacing
	if !(min(x, z) >= 0 && max(x, z) <= float32(h.n-1)) {
		return mgl32.Vec2{}
	}
	i, j := int(x+.5), int(z+.5)
	k := j*h.n + i
	if h.cells[k].Depth <= .002 {
		return mgl32.Vec2{}
	}
	var west, north float32
	if i > 0 {
		west = h.cells[k-1].Velocity[0]
	}
	if j > 0 {
		north = h.cells[k-h.n].Velocity[1]
	}
	v := h.cells[k].Velocity
	return mgl32.Vec2{
		west + (v[0]-west)*(x-float32(i)+.5),
		north + (v[1]-north)*(z-float32(j)+.5),
	}
}

func flowDepth(a, b WaterCell) float32 {
	return max(a.Depth+min(0, a.Bed-b.Bed), b.Depth+min(0, b.Bed-a.Bed))
}

// bedAt samples the bed in grid coordinates during the caustic march.
// Working in the grid frame keeps optical paths stable across rebases.
func (h *Catchment) bedAt(x, z float32) float32 {
	i, j := min(int(x), h.n-2), min(int(z), h.n-2)
	u, v := x-float32(i), z-float32(j)
	k := j*h.n + i
	a, b := h.cells[k].Bed, h.cells[k+h.n].Bed
	a += (h.cells[k+1].Bed - a) * u
	b += (h.cells[k+1+h.n].Bed - b) * u
	return a + (b-a)*v
}

// Sample interpolates water level, depth and advected foam.
func (h *Catchment) Sample(x, z float32) (level, depth, foam float32, ok bool) {
	x, z = (x-h.Min[0])/h.spacing, (z-h.Min[1])/h.spacing
	if !(min(x, z) >= 0 && max(x, z) <= float32(h.n-1)) {
		return
	}
	i, j := min(int(x), h.n-2), min(int(z), h.n-2)
	u, v := x-float32(i), z-float32(j)
	for k, w := range [4]float32{(1 - u) * (1 - v), u * (1 - v), (1 - u) * v, u * v} {
		c := h.cells[(j+k/2)*h.n+i+k%2]
		level += (c.Bed + c.Depth) * w
		depth += c.Depth * w
		foam += c.Foam * w
	}
	return level, depth, foam, true
}
