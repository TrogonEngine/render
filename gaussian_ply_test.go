package render

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"strings"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// Property order is deliberately different from the usual export order.
func splatFixture(encoding string, rest int) []byte {
	var b bytes.Buffer
	names := strings.Fields("opacity z y x nx f_dc_2 f_dc_1 f_dc_0 rot_2 rot_0 rot_1 rot_3 scale_1 scale_2 scale_0")
	values := []float32{6, 0, 0, 0, 0, 0, 0, 0, 0, 2, 0, 0, -1, -2, -1}
	for i := rest - 1; i >= 0; i-- {
		names = append(names, fmt.Sprintf("f_rest_%d", i))
		var v float32
		if i == 2 {
			v = 1
		}
		if i == rest-1 {
			v = -1
		}
		values = append(values, v)
	}
	fmt.Fprintf(&b, "ply\r\nformat %s 1.0\r\ncomment synthetic test\r\nelement vertex 1\r\n", encoding)
	for _, name := range names {
		fmt.Fprintf(&b, "property float %s\r\n", name)
	}
	b.WriteString("end_header\r\n")
	switch encoding {
	case "ascii":
		for _, v := range values {
			fmt.Fprint(&b, v, " ")
		}
		b.WriteByte('\n')
	case "binary_little_endian":
		_ = binary.Write(&b, binary.LittleEndian, values)
	case "binary_big_endian":
		_ = binary.Write(&b, binary.BigEndian, values)
	}
	return b.Bytes()
}

func TestGaussianPLY(t *testing.T) {
	for _, format := range []string{"ascii", "binary_little_endian", "binary_big_endian"} {
		for degree := range 4 {
			n := (degree + 1) * (degree + 1)
			cloud, err := DecodeGaussianPLY(splatFixture(format, 3*(n-1)))
			if err != nil || len(cloud) != 1 {
				t.Fatal(format, degree, err)
			}
			g := cloud[0]
			if g.Rotation != mgl32.QuatIdent() || len(g.SH) != n || math.Abs(float64(g.Scale[2])-math.Exp(-2)) > 1e-6 || math.Abs(float64(g.Color[3])-.997527) > 1e-5 {
				t.Fatal(g)
			}
			if n > 1 && (g.SH[3][0] != 1 || g.SH[n-1][2] != -1) {
				t.Fatal("SH channel order", g.SH)
			}
		}
	}
	// The addition theorem checks normalization at every degree.
	basis := splatBasis(mgl32.Vec3{.1, .4, -.8}, 16)
	for l := range 4 {
		var sum float32
		for _, v := range basis[l*l : (l+1)*(l+1)] {
			sum += v * v
		}
		if math.Abs(float64(sum)-float64(2*l+1)/(4*math.Pi)) > 1e-6 {
			t.Fatal(l, sum)
		}
	}
}

func TestGaussianPLYInvalid(t *testing.T) {
	good := splatFixture("binary_little_endian", 9)
	sub := func(src, dst string) []byte { return bytes.Replace(good, []byte(src), []byte(dst), 1) }
	for i, bad := range [][]byte{nil, good[:len(good)-1], append(bytes.Clone(good), 0), sub("vertex 1", "vertex 600000000"), sub("opacity", "ignored"), sub("nx", "opacity"), sub("f_rest_8", "f_rest_9"), splatFixture("ascii", 12), sub("float x", "list uchar float x"), bytes.Replace(splatFixture("ascii", 0), []byte("6 0 0"), []byte("NaN 0 0"), 1)} {
		if _, err := DecodeGaussianPLY(bad); err == nil {
			t.Fatalf("accepted invalid input %d", i)
		}
	}
	cloud, err := DecodeGaussianPLY(good)
	if err != nil {
		t.Fatal(err)
	}
	var p gfx.FramePacket
	if err := AppendGaussians(&p, cloud); err != nil {
		t.Fatal(err)
	}
	source := NewScene(&p)
	cloud[0].SH[3][0] = 0
	if p.GaussianSH[3][0] != 1 {
		t.Fatal("source cloud aliases packet")
	}
	p.GaussianSH[3][0] = .25
	if source.packet.GaussianSH[3][0] != 1 {
		t.Fatal("scene aliases packet")
	}
	rev := source.version
	source.Replace(&p)
	if source.packet.GaussianSH[3][0] != .25 || source.version == rev {
		t.Fatal("missed coefficient edit")
	}
	bad := cloud[0]
	bad.SH = bad.SH[:2]
	if AppendGaussians(&p, []Gaussian{cloud[0], bad}) == nil || len(p.Billboards) != 1 || len(p.GaussianSH) != 4 {
		t.Fatal("partial append")
	}
	p.Reset()
	if len(p.GaussianSH) != 0 {
		t.Fatal("stale coefficients after reset")
	}
}

func TestGaussianParallelView(t *testing.T) {
	// The two eyes have the same orientation. A point off the optical
	// axis only changes the direction in the perspective camera.
	view := mgl32.Translate3D(-1, 0, 0)
	p := gfx.FramePacket{Views: []gfx.View{
		{View: view, Proj: gfx.PerspectiveReverseZ(1, 1, .1)},
		{View: view, Proj: mgl32.Ortho(-3, 3, -3, 3, .1, 10)},
	}}
	g := Gaussian{Position: mgl32.Vec3{0, 0, -2}, Scale: mgl32.Vec3{.1, .1, .1},
		Color: mgl32.Vec4{.5, 1, 1, .7}, SH: []mgl32.Vec3{{}, {}, {}, {1, 0, 0}}}
	if err := AppendGaussians(&p, []Gaussian{g}); err != nil {
		t.Fatal(err)
	}
	r := Renderer{instData: make([]byte, 2*instanceStride)}
	if n := r.packQuads(&p, &instanceUploads{}, 0); n != len(r.instData) {
		t.Fatal("missing splat", n)
	}
	for i, red := range []float32{.5 + .488602512/float32(math.Sqrt(5)), .5} {
		got := math.Float32frombits(binary.LittleEndian.Uint32(r.instData[i*instanceStride+20:]))
		if want := splatLinear(red) * g.Color[0]; math.Abs(float64(got-want)) > 1e-6 {
			t.Fatalf("view %d red %g, want %g", i, got, want)
		}
	}
	if p.Billboards[0].Color != g.Color {
		t.Fatal("mutated shared tint")
	}
}

func TestGaussianTwoViews(t *testing.T) {
	if testing.Short() || !gfx.Backend(os.Getenv("GOD3_GFX_BACKEND")).DesktopCompute() {
		t.Skip("desktop GPU")
	}
	s := newStage(t, 96, 96, Config{AntiAliasing: AAOff, NoBackgroundPrewarm: true})
	cloud, err := DecodeGaussianPLY(splatFixture("binary_little_endian", 9))
	if err != nil {
		t.Fatal(err)
	}
	p := s.p
	if err = AppendGaussians(p, cloud); err != nil {
		t.Fatal(err)
	}
	p.Views = append(p.Views, p.Views[0])
	for i, x := range []float32{3, -3} {
		p.Views[i].View = mgl32.LookAtV(mgl32.Vec3{x, 0, 0}, mgl32.Vec3{}, mgl32.Vec3{0, 1, 0})
	}
	s.draw()
	pixels := make([]byte, 96*96*4)
	for i := range 2 {
		if err := s.r.ReadView(i, pixels); err != nil {
			t.Fatal(err)
		}
		c := pixels[4*(48*96+48):][:4]
		t.Log("view", i, c)
		if c[i*2] < 215 || c[2-i*2] > 15 || c[1] < 85 || c[1] > 190 {
			t.Fatal("wrong SH lobe", i, c)
		}
	}
}
