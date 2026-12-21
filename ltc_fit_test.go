package render

import (
	"bytes"
	"encoding/base64"
	"flag"
	"fmt"
	"math"
	"os"
	"runtime"
	"sync"
	"testing"

	"github.com/trogonengine/core/contracts/gfx/ibl"
)

// The fit of the area lights' LTC tables (Heitz, Dupuy, Hill and Neubelt,
// "Real-Time Polygonal-Light Shading with Linearly Transformed Cosines",
// 2016), ported from the paper's public fitLTC.cpp: for each roughness and
// view angle, a Nelder-Mead search for the linear transform of a clamped
// cosine that best matches the GGX lobe with cosine, starting from the
// neighbouring cell's answer. go test -run TestLTCTable -ltc.write
// rewrites ltc_table.go; -ltc.check fits the table again and compares.
var (
	ltcWrite = flag.Bool("ltc.write", false, "fit the LTC tables again and write ltc_table.go")
	ltcCheck = flag.Bool("ltc.check", false, "fit the LTC tables again and compare them with ltc_table.go")
)

const (
	ltcSamples  = 32 // per axis, for the fit's error and the lobe's moments
	ltcMinAlpha = 1e-5
)

// mat3 is column-major: m[c*3+r] is column c, row r.
type mat3 [9]float64

type vec3d [3]float64

func (m *mat3) mulVec(v vec3d) vec3d {
	return vec3d{
		m[0]*v[0] + m[3]*v[1] + m[6]*v[2],
		m[1]*v[0] + m[4]*v[1] + m[7]*v[2],
		m[2]*v[0] + m[5]*v[1] + m[8]*v[2],
	}
}

func (m *mat3) mul(b *mat3) mat3 {
	var o mat3
	for c := range 3 {
		for r := range 3 {
			o[c*3+r] = m[r]*b[c*3] + m[3+r]*b[c*3+1] + m[6+r]*b[c*3+2]
		}
	}
	return o
}

func (m *mat3) det() float64 {
	return m[0]*(m[4]*m[8]-m[7]*m[5]) - m[3]*(m[1]*m[8]-m[7]*m[2]) + m[6]*(m[1]*m[5]-m[4]*m[2])
}

func (m *mat3) inverse() mat3 {
	d := m.det()
	return mat3{
		(m[4]*m[8] - m[7]*m[5]) / d, -(m[1]*m[8] - m[7]*m[2]) / d, (m[1]*m[5] - m[4]*m[2]) / d,
		-(m[3]*m[8] - m[6]*m[5]) / d, (m[0]*m[8] - m[6]*m[2]) / d, -(m[0]*m[5] - m[3]*m[2]) / d,
		(m[3]*m[7] - m[6]*m[4]) / d, -(m[0]*m[7] - m[6]*m[1]) / d, (m[0]*m[4] - m[3]*m[1]) / d,
	}
}

func (v vec3d) dot(w vec3d) float64 { return v[0]*w[0] + v[1]*w[1] + v[2]*w[2] }
func (v vec3d) length() float64     { return math.Sqrt(v.dot(v)) }
func (v vec3d) scale(s float64) vec3d {
	return vec3d{v[0] * s, v[1] * s, v[2] * s}
}
func (v vec3d) add(w vec3d) vec3d { return vec3d{v[0] + w[0], v[1] + w[1], v[2] + w[2]} }
func (v vec3d) sub(w vec3d) vec3d { return vec3d{v[0] - w[0], v[1] - w[1], v[2] - w[2]} }
func (v vec3d) normalize() vec3d  { return v.scale(1 / v.length()) }
func (v vec3d) cross(w vec3d) vec3d {
	return vec3d{v[1]*w[2] - v[2]*w[1], v[2]*w[0] - v[0]*w[2], v[0]*w[1] - v[1]*w[0]}
}

// ggx is the GGX BRDF times the cosine, with Smith's height-correlated
// shadowing, and its sampling of the distribution of normals, as in the
// paper's code.
type ggx struct{}

func (ggx) lambda(alpha, cos float64) float64 {
	if cos >= 1 {
		return 0
	}
	a := 1 / alpha / math.Tan(math.Acos(cos))
	return 0.5 * (-1 + math.Sqrt(1+1/a/a))
}

func (g ggx) eval(v, l vec3d, alpha float64) (value, pdf float64) {
	if v[2] <= 0 {
		return 0, 0
	}
	lv := g.lambda(alpha, v[2])
	g2 := 0.0
	if l[2] > 0 {
		g2 = 1 / (1 + lv + g.lambda(alpha, l[2]))
	}
	h := v.add(l).normalize()
	sx, sy := h[0]/h[2], h[1]/h[2]
	d := 1 / (1 + (sx*sx+sy*sy)/alpha/alpha)
	d = d * d / (math.Pi * alpha * alpha * h[2] * h[2] * h[2] * h[2])
	pdf = math.Abs(d * h[2] / 4 / v.dot(h))
	return d * g2 / 4 / v[2], pdf
}

func (ggx) sample(v vec3d, alpha, u1, u2 float64) vec3d {
	phi := 2 * math.Pi * u1
	r := alpha * math.Sqrt(u2/(1-u2))
	n := vec3d{r * math.Cos(phi), r * math.Sin(phi), 1}.normalize()
	return v.scale(-1).add(n.scale(2 * n.dot(v)))
}

// ltcLobe is a clamped cosine transformed by m: m = [x y z] * diag(m11,
// m22, 1) with m13 in column 2, row 0.
type ltcLobe struct {
	x, y, z            vec3d
	m11, m22, m13      float64
	m, inv             mat3
	det                float64
	magnitude, fresnel float64
}

func (l *ltcLobe) update() {
	frame := mat3{l.x[0], l.x[1], l.x[2], l.y[0], l.y[1], l.y[2], l.z[0], l.z[1], l.z[2]}
	s := mat3{l.m11, 0, 0, 0, l.m22, 0, l.m13, 0, 1}
	l.m = frame.mul(&s)
	l.inv = l.m.inverse()
	l.det = math.Abs(l.m.det())
}

func (l *ltcLobe) eval(d vec3d) float64 {
	o := l.inv.mulVec(d).normalize()
	t := l.m.mulVec(o)
	n := t.length()
	jacobian := l.det / (n * n * n)
	return l.magnitude * max(0, o[2]) / math.Pi / jacobian
}

func (l *ltcLobe) sample(u1, u2 float64) vec3d {
	theta := math.Acos(math.Sqrt(u1))
	phi := 2 * math.Pi * u2
	return l.m.mulVec(vec3d{math.Sin(theta) * math.Cos(phi), math.Sin(theta) * math.Sin(phi), math.Cos(theta)}).normalize()
}

// ltcError is the fit's error: |brdf - ltc|^3 by multiple importance
// sampling of both.
func ltcError(l *ltcLobe, v vec3d, alpha float64) float64 {
	var g ggx
	var sum float64
	for j := range ltcSamples {
		for i := range ltcSamples {
			u1 := (float64(i) + 0.5) / ltcSamples
			u2 := (float64(j) + 0.5) / ltcSamples
			for _, d := range [2]vec3d{l.sample(u1, u2), g.sample(v, alpha, u1, u2)} {
				b, pdfB := g.eval(v, d, alpha)
				e := l.eval(d)
				pdfL := e / l.magnitude
				err := math.Abs(b - e)
				if pdfB+pdfL > 0 {
					sum += err * err * err / (pdfL + pdfB)
				}
			}
		}
	}
	return sum / (ltcSamples * ltcSamples)
}

// ltcMoments returns the lobe's norm, its Fresnel part and its average
// direction.
func ltcMoments(v vec3d, alpha float64) (norm, fresnel float64, dir vec3d) {
	var g ggx
	for j := range ltcSamples {
		for i := range ltcSamples {
			u1 := (float64(i) + 0.5) / ltcSamples
			u2 := (float64(j) + 0.5) / ltcSamples
			l := g.sample(v, alpha, u1, u2)
			b, pdf := g.eval(v, l, alpha)
			if pdf > 0 {
				w := b / pdf
				h := v.add(l).normalize()
				norm += w
				fresnel += w * math.Pow(1-max(v.dot(h), 0), 5)
				dir = dir.add(l.scale(w))
			}
		}
	}
	dir[1] = 0
	return norm / (ltcSamples * ltcSamples), fresnel / (ltcSamples * ltcSamples), dir.normalize()
}

// nelderMead minimises f over three parameters from start, as the paper's
// code does (including its shrink step, which keeps the first point).
func nelderMead(start [3]float64, delta, tolerance float64, iterations int, f func([3]float64) float64) [3]float64 {
	var s [4][3]float64
	var fs [4]float64
	for i := range s {
		s[i] = start
		if i > 0 {
			s[i][i-1] += delta
		}
		fs[i] = f(s[i])
	}
	lo := 0
	for range iterations {
		lo = 0
		hi, nh := 0, 0
		for i := 1; i < 4; i++ {
			if fs[i] < fs[lo] {
				lo = i
			}
			if fs[i] > fs[hi] {
				nh, hi = hi, i
			} else if fs[i] > fs[nh] {
				nh = i
			}
		}
		a, b := math.Abs(fs[lo]), math.Abs(fs[hi])
		if 2*math.Abs(a-b) < (a+b)*tolerance {
			break
		}
		var o [3]float64
		for i := range 4 {
			if i != hi {
				for k := range 3 {
					o[k] += s[i][k]
				}
			}
		}
		var r, e, c [3]float64
		for k := range 3 {
			o[k] /= 3
			r[k] = o[k] + (o[k] - s[hi][k])
		}
		fr := f(r)
		if fr < fs[lo] {
			for k := range 3 {
				e[k] = o[k] + 2*(r[k]-o[k])
			}
			if fe := f(e); fe < fr {
				s[hi], fs[hi] = e, fe
			} else {
				s[hi], fs[hi] = r, fr
			}
			continue
		}
		if fr < fs[nh] {
			s[hi], fs[hi] = r, fr
			continue
		}
		if fr < fs[hi] {
			for k := range 3 {
				c[k] = o[k] + 0.5*(r[k]-o[k])
			}
			if fc := f(c); fc <= fr {
				s[hi], fs[hi] = c, fc
				continue
			}
		} else {
			for k := range 3 {
				c[k] = o[k] - 0.5*(o[k]-s[hi][k])
			}
			if fc := f(c); fc < fs[hi] {
				s[hi], fs[hi] = c, fc
				continue
			}
		}
		for i := 1; i < 4; i++ {
			for k := range 3 {
				s[i][k] = s[lo][k] + 0.5*(s[i][k]-s[lo][k])
			}
			fs[i] = f(s[i])
		}
	}
	return s[lo]
}

// ltcCell fits one cell. l carries the starting guess in and the fit out.
func ltcCell(l *ltcLobe, a, t int, prev *mat3) {
	x := float64(t) / (ltcSize - 1)
	theta := min(1.57, math.Acos(1-x*x))
	v := vec3d{math.Sin(theta), 0, math.Cos(theta)}
	rough := float64(a) / (ltcSize - 1)
	alpha := max(rough*rough, ltcMinAlpha)
	var dir vec3d
	l.magnitude, l.fresnel, dir = ltcMoments(v, alpha)
	isotropic := t == 0
	if isotropic {
		l.x, l.y, l.z = vec3d{1, 0, 0}, vec3d{0, 1, 0}, vec3d{0, 0, 1}
		if prev == nil {
			l.m11, l.m22 = 1, 1
		} else {
			l.m11, l.m22 = prev[0], prev[4]
		}
		l.m13 = 0
	} else {
		l.x, l.y, l.z = vec3d{dir[2], 0, -dir[0]}, vec3d{0, 1, 0}, dir
	}
	l.update()
	set := func(p [3]float64) {
		m11, m22 := max(p[0], 1e-7), max(p[1], 1e-7)
		if isotropic {
			l.m11, l.m22, l.m13 = m11, m11, 0
		} else {
			l.m11, l.m22, l.m13 = m11, m22, p[2]
		}
		l.update()
	}
	best := nelderMead([3]float64{l.m11, l.m22, l.m13}, 0.05, 1e-5, 100, func(p [3]float64) float64 {
		set(p)
		return ltcError(l, v, alpha)
	})
	set(best)
}

// fitLTC fits the whole table: the matrices and the norm and Fresnel part
// of each cell, at a + t*ltcSize. Rows of one roughness depend on their
// previous view angle, and the first column on the next rougher cell, so
// the first column runs first and then the rows run in parallel.
func fitLTC() (ms []mat3, amp [][2]float64) {
	ms = make([]mat3, ltcSize*ltcSize)
	amp = make([][2]float64, ltcSize*ltcSize)
	first := make([]ltcLobe, ltcSize)
	for a := ltcSize - 1; a >= 0; a-- {
		var prev *mat3
		if a < ltcSize-1 {
			prev = &ms[a+1]
		}
		if a < ltcSize-1 {
			first[a] = first[a+1]
		}
		ltcCell(&first[a], a, 0, prev)
		ms[a], amp[a] = first[a].m, [2]float64{first[a].magnitude, first[a].fresnel}
	}
	var wg sync.WaitGroup
	jobs := make(chan int)
	for range max(1, runtime.GOMAXPROCS(0)/2) {
		wg.Go(func() {
			for a := range jobs {
				l := first[a]
				for t := 1; t < ltcSize; t++ {
					ltcCell(&l, a, t, nil)
					ms[a+t*ltcSize], amp[a+t*ltcSize] = l.m, [2]float64{l.magnitude, l.fresnel}
				}
			}
		})
	}
	for a := range ltcSize {
		jobs <- a
	}
	close(jobs)
	wg.Wait()
	return ms, amp
}

// ltcEncode packs the fit as ltcTable holds it: per cell, the inverse
// matrix's four free terms over its middle one, then the norm and Fresnel
// part, as half floats.
func ltcEncode(ms []mat3, amp [][2]float64) []byte {
	out := make([]byte, 0, len(ms)*12)
	var h [2]byte
	put := func(v float64) {
		ibl.PutF16(h[:], float32(min(max(v, -65504), 65504)))
		out = append(out, h[:]...)
	}
	for i := range ms {
		m := ms[i]
		// The paper's code drops the terms the isotropic fit leaves at zero.
		m[3], m[1], m[5], m[7] = 0, 0, 0, 0
		inv := m.inverse()
		inv = mat3{inv[0] / inv[4], inv[1] / inv[4], inv[2] / inv[4], inv[3] / inv[4], 1, inv[5] / inv[4], inv[6] / inv[4], inv[7] / inv[4], inv[8] / inv[4]}
		for _, v := range [6]float64{inv[0], inv[2], inv[6], inv[8], amp[i][0], amp[i][1]} {
			put(v)
		}
	}
	return out
}

func TestLTCTable(t *testing.T) {
	if !*ltcWrite && !*ltcCheck {
		t.Skip("fitting takes a minute: -ltc.write or -ltc.check")
	}
	data := ltcEncode(fitLTC())
	if *ltcCheck {
		if want := ltcData(); !bytes.Equal(data, want) {
			t.Fatal("ltc_table.go differs from a new fit")
		}
		return
	}
	var b bytes.Buffer
	b.WriteString("// Code generated by go test -run TestLTCTable -ltc.write. DO NOT EDIT.\n\npackage render\n\n")
	b.WriteString("// ltcTable is the fit of ltc_fit_test.go, base64: for each of 64 view\n")
	b.WriteString("// angles (rows) and 64 roughnesses, six half floats.\n")
	b.WriteString("const ltcTable = \"\" +\n")
	s := base64.StdEncoding.EncodeToString(data)
	for len(s) > 0 {
		n := min(len(s), 96)
		end := " +\n"
		if n == len(s) {
			end = "\n"
		}
		fmt.Fprintf(&b, "\t%q%s", s[:n], end)
		s = s[n:]
	}
	if err := os.WriteFile("ltc_table.go", b.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

// ltcEdge is the vector form factor of the arc from v1 to v2, unit
// vectors, with the rational fit of acos(x)/sin(acos(x))/2pi that
// pbr.wgsl uses.
func ltcEdge(v1, v2 vec3d) vec3d {
	x := v1.dot(v2)
	y := math.Abs(x)
	a := 0.8543985 + (0.4965155+0.0145206*y)*y
	b := 3.4175940 + (4.1616724+y)*y
	th := a / b
	if x <= 0 {
		th = 0.5/math.Sqrt(max(1-x*x, 1e-7)) - th
	}
	return v1.cross(v2).scale(th)
}

// ltcIntegrate is pbr.wgsl's area_form_factor: the clamped cosine's
// integral over a polygon (vertices around its front normal, relative to
// the shading point, in the frame of the normal and the view) after minv,
// the polygon clipped to the horizon first when it crosses it.
func ltcIntegrate(minv *mat3, poly []vec3d, front bool) float64 {
	var p [9]vec3d
	lo, hi := math.Inf(1), math.Inf(-1)
	for i := range poly {
		p[i] = minv.mulVec(poly[i])
		lo, hi = min(lo, p[i][2]), max(hi, p[i][2])
	}
	n := len(poly)
	switch {
	case hi <= 0:
		return 0
	case lo < 0:
		// Sutherland-Hodgman against z = 0.
		var c [9]vec3d
		k := 0
		for i := range n {
			a, b := p[i], p[(i+1)%n]
			if a[2] >= 0 {
				c[k] = a
				k++
			}
			if (a[2] >= 0) != (b[2] >= 0) {
				c[k] = a.add(b.sub(a).scale(a[2] / (a[2] - b[2])))
				k++
			}
		}
		p, n = c, k
	}
	var f vec3d
	for i := range n {
		f = f.add(ltcEdge(p[i].normalize(), p[(i+1)%n].normalize()))
	}
	if front {
		f = f.scale(-1)
	}
	return max(f[2], 0)
}

// ltcLookup reads the table like the GPU: bilinear, half a texel in.
func ltcLookup(rough, nv float64) (minv mat3, norm, fresnel float64) {
	d := ltcData()
	half := func(i int) float64 {
		h := uint16(d[i]) | uint16(d[i+1])<<8
		e, m := int(h>>10)&31, float64(h&1023)
		v := (1 + m/1024) * math.Pow(2, float64(e-15))
		if e == 0 {
			v = m * math.Pow(2, -24)
		}
		if h&0x8000 != 0 {
			v = -v
		}
		return v
	}
	u := rough*(ltcSize-1)/ltcSize + 0.5/ltcSize
	v := math.Sqrt(1-nv)*(ltcSize-1)/ltcSize + 0.5/ltcSize
	x, y := u*ltcSize-0.5, v*ltcSize-0.5
	x0, y0 := int(math.Floor(x)), int(math.Floor(y))
	fx, fy := x-float64(x0), y-float64(y0)
	var c [6]float64
	for k := range 4 {
		xi, yi := min(max(x0+k&1, 0), ltcSize-1), min(max(y0+k>>1, 0), ltcSize-1)
		w := (fx*float64(k&1) + (1-fx)*float64(1-k&1)) * (fy*float64(k>>1) + (1-fy)*float64(1-k>>1))
		for j := range c {
			c[j] += w * half((xi+yi*ltcSize)*12+j*2)
		}
	}
	return mat3{c[0], 0, c[1], 0, 1, 0, c[2], 0, c[3]}, c[4], c[5]
}

// rectAt is a rectangle centred at c facing n, with sides along r and
// n cross r, its vertices around n.
func rectAt(c, n, r vec3d, w, h float64) []vec3d {
	u := n.cross(r)
	r, u = r.scale(w/2), u.scale(h/2)
	return []vec3d{c.sub(r).sub(u), c.add(r).sub(u), c.add(r).add(u), c.sub(r).add(u)}
}

// bruteRect integrates f(l) over the rectangle's solid angle seen from the
// origin by sampling its area.
func bruteRect(poly []vec3d, f func(l vec3d) float64) float64 {
	const n = 400
	e1, e2 := poly[1].sub(poly[0]), poly[3].sub(poly[0])
	area := e1.cross(e2).length()
	normal := e1.cross(e2).normalize()
	var sum float64
	for i := range n {
		for j := range n {
			p := poly[0].add(e1.scale((float64(i) + .5) / n)).add(e2.scale((float64(j) + .5) / n))
			d := p.length()
			l := p.scale(1 / d)
			sum += f(l) * math.Abs(l.dot(normal)) / (d * d)
		}
	}
	return sum * area / (n * n)
}

// The table and the form factor reproduce the GGX lobe and the cosine over
// rectangle lights: the area lights' shading against brute force.
func TestLTCMatchesGGX(t *testing.T) {
	var g ggx
	for _, c := range []struct {
		rough, view float64 // view angle from the normal, radians
		at          vec3d   // the light's centre; it faces the origin
		size        float64
		tolerance   float64
	}{
		{.5, 0, vec3d{0, 0, 2}, 1, .06},
		{.5, .8, vec3d{-1.5, .3, 1.5}, 1, .08},
		{.3, .6, vec3d{-1.2, 0, 1.8}, .5, .1},
		{.8, 1.1, vec3d{-1, .5, 1}, 1.5, .08},
		{1, .3, vec3d{1, 1, 2}, 1, .06},
		// Across the horizon: the cosine is clipped exactly, the lobe's fit
		// is looser near it.
		{.5, .5, vec3d{-1, 0, .2}, 1, .15},
	} {
		v := vec3d{math.Sin(c.view), 0, math.Cos(c.view)}
		n := c.at.scale(-1).normalize()
		r := vec3d{0, 1, 0}.cross(n).normalize()
		poly := rectAt(c.at, n, r, c.size, c.size)
		alpha := c.rough * c.rough
		want := bruteRect(poly, func(l vec3d) float64 {
			b, _ := g.eval(v, l, alpha)
			return b
		})
		minv, norm, _ := ltcLookup(c.rough, v[2])
		got := norm * ltcIntegrate(&minv, poly, true)
		if math.Abs(got-want) > c.tolerance*want {
			t.Errorf("rough %v, view %v: LTC %.5f, GGX %.5f", c.rough, c.view, got, want)
		}
		t.Logf("rough %v, view %v: LTC %.5f, GGX %.5f", c.rough, c.view, got, want)
		ident := mat3{1, 0, 0, 0, 1, 0, 0, 0, 1}
		diffuse := ltcIntegrate(&ident, poly, true)
		wantD := bruteRect(poly, func(l vec3d) float64 { return max(l[2], 0) / math.Pi })
		t.Logf("form factor %.5f, cosine %.5f", diffuse, wantD)
		if math.Abs(diffuse-wantD) > 2e-3*wantD {
			t.Errorf("rough %v, view %v: form factor %.5f, want %.5f", c.rough, c.view, diffuse, wantD)
		}
		// Seen from behind, a one-sided light's polygon winds the other way.
		if back := ltcIntegrate(&ident, poly, false); back > 1e-6 {
			t.Errorf("from the back, form factor %v", back)
		}
	}
}
