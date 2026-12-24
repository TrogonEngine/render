package landform

import (
	"errors"
	"math"
)

// SkyView estimates the fraction of diffuse skylight reaching a horizontal
// patch at each height sample. Radius and spacing are in metres. Use a
// radius-wide border around streamed tiles and discard the border afterwards.
// Beyond the edge of the supplied grid the sky is assumed to be open.
func SkyView(heights []float32, cols int, spacing, radius float32) ([]float32, error) {
	if cols < 2 || len(heights)%cols != 0 || len(heights)/cols < 2 ||
		!(spacing > 0 && radius >= 0 && spacing < 1e10 && radius < 1e10) {
		return nil, errors.New("landform: invalid sky view field")
	}
	for _, h := range heights {
		if !(h > -1e10 && h < 1e10) {
			return nil, errors.New("landform: invalid elevation")
		}
	}
	rows := len(heights) / cols
	view := make([]float32, len(heights))
	for _, d := range [...][2]int{{1, 0}, {1, 1}, {0, 1}, {-1, 1}, {-1, 0}, {-1, -1}, {0, -1}, {1, -1}} {
		step := d[0] + cols*d[1]
		run := float64(spacing)
		if d[0] != 0 && d[1] != 0 {
			run *= math.Sqrt2
		}
		limit := int(min(float64(max(cols, rows)), float64(radius)/run))
		for i, h := range heights {
			x, y := i%cols, i/cols
			var slope float64
			// Sample densely near the receiver, then use progressively
			// wider rings. Only the highest horizon in each sector counts.
			for r := 1; r <= limit; r += max(1, r/2) {
				if uint(x+r*d[0]) >= uint(cols) || uint(y+r*d[1]) >= uint(rows) {
					break
				}
				rise := float64(heights[i+r*step] - h)
				slope = max(slope, rise/(run*float64(r)))
			}
			// Cosine-weighted integral from the horizon to the zenith.
			view[i] += float32(.125 / (1 + slope*slope))
		}
	}
	return view, nil
}
