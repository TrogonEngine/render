package render

import (
	"errors"
	"fmt"
	"image"
	"math"
	"slices"
	"strings"
)

// Projector is a normalized scalar intensity map. IES maps are indexed
// by azimuth and polar angle. Image maps cover the full spot cone.
type Projector struct {
	Polar  bool
	Pixels [256 * 256]byte
}

func ProjectImage(im image.Image) (*Projector, error) {
	if im == nil || im.Bounds().Empty() {
		return nil, errors.New("empty projection")
	}
	m := new(Projector)
	b := im.Bounds()
	for y := range 256 {
		for x := range 256 {
			r, g, b, _ := im.At(b.Min.X+x*b.Dx()/256, b.Min.Y+y*b.Dy()/256).RGBA()
			m.Pixels[y*256+x] = byte((r*54 + g*183 + b*19) >> 16)
		}
	}
	return m, nil
}

// ParseIES reads Type C, TILT=NONE photometric data and returns the
// normalized distribution and peak candela (before a luminaire dimmer).
func ParseIES(data []byte) (*Projector, float32, error) {
	if len(data) > 16<<20 {
		return nil, 0, errors.New("IES file too large")
	}
	_, body, ok := strings.Cut(strings.ReplaceAll(string(data), "\r", ""), "TILT=NONE\n")
	if !ok {
		return nil, 0, errors.New("expected IES with TILT=NONE")
	}
	r := strings.NewReader(strings.ReplaceAll(body, ",", " "))
	var lamps, nv, nh, typ, units int
	var lumens, mult, w, l, h, ballast, reserved, watts float64
	if _, err := fmt.Fscan(r, &lamps, &lumens, &mult, &nv, &nh, &typ, &units, &w, &l, &h, &ballast, &reserved, &watts); err != nil || typ != 1 || lamps < 1 || nv < 2 || nh < 1 || nv > 2048 || nh > 2048 || nv*nh > 1048576 || !(mult > 0 && mult < 1e10) {
		return nil, 0, errors.New("invalid Type C photometry header")
	}
	vert, hor, candela := make([]float64, nv), make([]float64, nh), make([]float64, nv*nh)
	for k, values := range [][]float64{vert, hor, candela} {
		for i := range values {
			if _, err := fmt.Fscan(r, &values[i]); err != nil || !(values[i] >= 0 && values[i] <= 1e18) || k < 2 && i > 0 && values[i] <= values[i-1] {
				return nil, 0, errors.New("invalid IES angle or intensity")
			}
		}
	}
	peak := slices.Max(candela)
	if peak == 0 || vert[nv-1] > 180 || hor[0] != 0 || nh > 1 && hor[nh-1] != 90 && hor[nh-1] != 180 && hor[nh-1] != 360 {
		return nil, 0, errors.New("unsupported angular coverage or dark lamp")
	}
	sample := func(values []float64, a float64) (int, int, float64) {
		i, _ := slices.BinarySearch(values, a)
		if i == 0 {
			return 0, 0, 0
		}
		if i == len(values) {
			return i - 1, i - 1, 0
		}
		return i - 1, i, (a - values[i-1]) / (values[i] - values[i-1])
	}
	out := &Projector{Polar: true}
	for y := range 256 {
		angle := 180 * float64(y) / 255
		if angle < vert[0] || angle > vert[nv-1] {
			continue
		}
		i, j, u := sample(vert, angle)
		row := func(k int) float64 { return candela[k*nv+i]*(1-u) + candela[k*nv+j]*u }
		for x := range 256 {
			az := 360 * float64(x) / 255
			if hor[nh-1] <= 180 {
				az = min(az, 360-az)
			}
			if hor[nh-1] == 90 {
				az = min(az, 180-az)
			}
			a, b, v := sample(hor, az)
			out.Pixels[y*256+x] = byte(math.Round(255 * (row(a)*(1-v) + row(b)*v) / peak))
		}
	}
	return out, float32(peak * mult), nil
}

func appendProjectors(buf []byte, ps []*Projector) ([]byte, error) {
	if len(ps) > 64 {
		return nil, errors.New("at most 64 projected light maps")
	}
	for _, p := range ps {
		if p == nil {
			return nil, errors.New("nil light map")
		}
		header := [16]byte{}
		if p.Polar {
			header[0] = 1
		}
		buf = append(buf, header[:]...)
		buf = append(buf, p.Pixels[:]...)
	}
	return buf, nil
}
