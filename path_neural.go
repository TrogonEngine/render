package render

import (
	"encoding/binary"
	"fmt"
	"math"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/pathdenoise"
)

// pathWeights uploads the trained network once.
func (r *Renderer) pathWeights() (gfx.BufferID, error) {
	p := &r.path
	if p.weights != 0 {
		return p.weights, nil
	}
	m, err := pathdenoise.Trained()
	if err != nil {
		return 0, err
	}
	data := packedNetwork(m)
	buf, err := r.dev.CreateBuffer(&gfx.BufferDesc{Label: "path.network", Size: uint64(len(data)),
		Usage: gfx.BufferStorage | gfx.BufferCopyDst, Tag: gfx.MemOther})
	if err != nil {
		return 0, err
	}
	if err := r.dev.WriteBuffer(buf, 0, data); err != nil {
		r.Defer(buf.Resource())
		return 0, err
	}
	p.weights = buf
	return buf, nil
}

// packedNetwork puts the weights of four outputs side by side, so that the
// shader computes them together.
func packedNetwork(m *pathdenoise.Model) []byte {
	var out []byte
	layer := func(w []float32, outputs int) {
		row := len(w) / outputs
		for first := 0; first < outputs; first += 4 {
			for j := range row {
				for i := first; i < first+4; i++ {
					v := float32(0)
					if i < outputs {
						v = w[i*row+j]
					}
					out = binary.LittleEndian.AppendUint32(out, math.Float32bits(v))
				}
			}
		}
	}
	first := pathdenoise.Hidden * (9*pathdenoise.Inputs + 1)
	second := first + pathdenoise.Hidden*(pathdenoise.Hidden+1)
	layer(m[:first], pathdenoise.Hidden)
	layer(m[first:second], pathdenoise.Hidden)
	layer(m[second:], pathdenoise.Outputs)
	return out
}

// CaptureTracedLight renders p, whose only view must trace its lighting, and
// reads the light of each pixel back: as the smoothing passes receive it, or
// smoothed. Tools train and judge the network with it. The picture of the
// view is of no use when smoothed is false. It returns gfx.ErrUnsupported
// while the view cannot trace, which includes the first frames.
func (r *Renderer) CaptureTracedLight(p *gfx.FramePacket, smoothed bool) (*pathdenoise.Image, error) {
	reader, ok := r.dev.(gfx.BufferReader)
	if !ok || p == nil || len(p.Views) != 1 {
		return nil, fmt.Errorf("render: capturing traced light needs one view: %w", gfx.ErrUnsupported)
	}
	r.path.capture = !smoothed
	err := r.Render(p)
	r.path.capture = false
	if err != nil {
		return nil, err
	}
	if r.LightTracingActive(0) == gfx.TracedLightOff {
		return nil, fmt.Errorf("render: the view does not trace its lighting: %w", gfx.ErrUnsupported)
	}
	t := &r.views[0]
	g := &t.path
	raw := make([]byte, pathBytes(t.bw, t.bh))
	if err := reader.ReadBuffer(g.buf, 0, raw); err != nil {
		return nil, err
	}
	texels := make([]byte, int(t.w)*int(t.h)*8)
	if err := r.dev.ReadTextureRegion(g.surface, t.w, t.h, texels); err != nil {
		return nil, err
	}
	u := func(i int) uint32 { return binary.LittleEndian.Uint32(raw[4*i:]) }
	f := func(i int) float32 { return math.Float32frombits(u(i)) }
	v3 := func(i int) mgl32.Vec3 { return mgl32.Vec3{f(i), f(i + 1), f(i + 2)} }
	half := func(i int) (a, b float32) {
		w := u(i)
		return halfFloat(uint16(w)), halfFloat(uint16(w >> 16))
	}
	w, h, bank := int(t.w), int(t.h), int(u(6))
	at := func(section, words, x, y int) int {
		return pathPixelsAt/4 + int(u(7))*section + (y*int(u(10))+x)*words
	}
	source := 4 // PATH_B
	if smoothed {
		source = int(u(13))
	}
	im := &pathdenoise.Image{W: w, H: h, Exposure: f(15), Light: make([]pathdenoise.Light, w*h),
		Surface: make([]pathdenoise.Surface, w*h), Want: make([][3]float32, w*h), Skip: make([]bool, w*h)}
	for y := range h {
		for x := range w {
			i := y*w + x
			l, s := &im.Light[i], &im.Surface[i]
			j := at(source, 4, x, y)
			l.Diffuse[0], l.Diffuse[1] = half(j)
			l.Diffuse[2], l.Specular[0] = half(j + 1)
			l.Specular[1], l.Specular[2] = half(j + 2)
			l.Variance[0], l.Variance[1] = half(j + 3)
			j = at(20+3*bank, 3, x, y)
			if s.Z = f(j); s.Z <= 0 {
				continue
			}
			n := u(j + 1)
			s.Normal = unfold(max(-1, float32(int16(n))/32767), max(-1, float32(int16(n>>16))/32767))
			m := u(j + 2)
			d, e := float32(m&255)/255, float32(m>>8&255)/255
			s.Diffuse, s.F0, s.Rough = d*d, e*e, float32(m>>16&255)/255
			s.Glass = m>>24 == 2
			s.Frames, s.Distance = half(at(8+6*bank, 6, x, y) + 4)
			s.Distance = max(0, min(60000, s.Distance))
			nx, ny := (float32(x)+.5)/float32(w)*2-1, 1-(float32(y)+.5)/float32(h)*2
			ray := v3(57).Add(v3(51).Mul(nx)).Add(v3(54).Mul(ny))
			s.Position = v3(48).Add(ray.Mul(s.Z))
			if s.Glass {
				s.Coat = [3]float32{1, 1, 1}
				continue
			}
			s.Body, s.Coat = surfaceColors(texels[i*8:], ray.Normalize().Mul(-1))
		}
	}
	return im, nil
}

func halfFloat(h uint16) float32 {
	e, m := int(h>>10&31), float64(h&1023)
	v := math.Ldexp(1024+m, e-25)
	switch e {
	case 0:
		v = math.Ldexp(m, -24)
	case 31:
		v = 65504
	}
	if h>>15 != 0 {
		v = -v
	}
	return float32(v)
}

func unfold(x, y float32) mgl32.Vec3 {
	abs := func(v float32) float32 { return max(v, -v) }
	z := 1 - abs(x) - abs(y)
	if z < 0 {
		a, b := 1-abs(y), 1-abs(x)
		if x < 0 {
			a = -a
		}
		if y < 0 {
			b = -b
		}
		x, y = a, b
	}
	return mgl32.Vec3{x, y, z}.Normalize()
}

// surfaceColors are the factors path_resolve.wgsl gives the light of an
// opaque pixel, from its texel in the surface buffer.
func surfaceColors(texel []byte, eye mgl32.Vec3) (body, coat [3]float32) {
	var c [4]uint32
	for i := range c {
		h := uint32(binary.LittleEndian.Uint16(texel[2*i:]))
		c[i] = h>>1&0x4000 | ((h>>10&31)-8)<<10 | h&1023
	}
	metal := float32(c[1]>>9) / 63
	rough := float64(max(float32(c[2]>>11|c[3]>>11<<4)/127, .045))
	n := unfold(float32(c[2]&2047)/1023-1, float32(c[3]&2047)/1023-1)
	if facing := n.Dot(eye); facing < .02 {
		n = n.Add(eye.Mul(.02 - facing)).Normalize()
	}
	nv := float64(max(n.Dot(eye), .0001))
	x, y, z, w := 1-rough, .0425-.0275*rough, 1.04-.572*rough, .022*rough-.04
	a := min(x*x, math.Exp2(-9.28*nv))*x + y
	scale, bias := float32(z-1.04*a), float32(w+1.04*a)
	for i, q := range [3]uint32{c[0] & 255, c[0]>>8 | c[1]&1<<7, c[1] >> 1 & 255} {
		albedo := float32(q) / 255
		albedo *= albedo
		f0 := .04 + metal*(albedo-.04)
		gain := f0 * (1/max(.25, min(1, scale+bias)) - 1)
		body[i] = albedo * (1 - metal)
		coat[i] = max((f0*scale+bias)*(1+gain), .001)
	}
	return body, coat
}
