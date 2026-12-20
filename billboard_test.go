package render

import (
	"encoding/binary"
	"math"
	"testing"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

func TestBillboardBatch(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{ShadowSize: 64, ProbeSize: 16})
	defer closeAll(t, r, dev)
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	p := packet(nil, 0)
	draw := func() gfx.RenderStats {
		before := r.Stats()
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
		now := r.Stats()
		now.Draws -= before.Draws
		now.Instances -= before.Instances
		return now
	}
	draw()
	baseline := draw()
	for i := range 900 {
		p.Billboards = append(p.Billboards, gfx.Billboard{Emitter: uint32(i / 150), Position: mgl32.Vec3{0, 0, -float32(i + 1)}})
	}
	draw()
	now := draw()
	if now.Draws != baseline.Draws+1 || now.Instances != baseline.Instances+900 {
		t.Fatal(now.Draws, baseline.Draws, now.Instances, baseline.Instances)
	}
	if a := testing.AllocsPerRun(50, func() {
		if err := r.Render(p); err != nil {
			panic(err)
		}
	}); a != 0 {
		t.Fatal("allocations", a)
	}
	p.Reset()
	if len(p.Billboards) != 0 {
		t.Fatal("stale particles")
	}
}

func TestQuadOrder(t *testing.T) {
	p := packet(nil, 0)
	p.Billboards = []gfx.Billboard{
		{Layer: 1, Emitter: 1},
		{Emitter: 2, Center: mgl32.Vec3{0, 0, -2}, Position: mgl32.Vec3{0, 0, -3}},
		{Emitter: 1, Center: mgl32.Vec3{0, 0, -2}, Position: mgl32.Vec3{0, 0, -1}},
		{Emitter: 1, Center: mgl32.Vec3{0, 0, -2}, Position: mgl32.Vec3{0, 0, -4}},
		{Emitter: 3, Center: mgl32.Vec3{0, 0, -5}},
	}
	r := Renderer{instData: make([]byte, len(p.Billboards)*instanceStride)}
	for _, want := range [][5]int{{4, 3, 2, 1, 0}, {2, 3, 1, 4, 0}} {
		r.packQuads(p, &instanceUploads{}, 0)
		for i, d := range r.quadOrder {
			if d.index != want[i] {
				t.Fatal(r.quadOrder, want)
			}
		}
		p.Views[0].View = mgl32.Scale3D(-1, 1, -1)
	}
}

// The plane's ordering follows the eye, even at grazing angles where an
// emitter centre alone would place the steam on the wrong side.
func TestGlassLayerPerView(t *testing.T) {
	p := packet(nil, 0)
	p.Views = append(p.Views, p.Views[0])
	p.Views[0].View = mgl32.Translate3D(0, 0, -1)
	p.Views[1].View = mgl32.Translate3D(0, 0, 1)
	p.Billboards = []gfx.Billboard{
		{Emitter: 1, Color: mgl32.Vec4{1, 0, 0, 1}},
		{Emitter: 2, Layer: 1, Right: mgl32.Vec3{1, 0, 0}, Up: mgl32.Vec3{0, 1, 0}},
	}
	r := Renderer{instData: make([]byte, 4*instanceStride)}
	r.packQuads(p, &instanceUploads{}, 0)
	for i, want := range []float32{1, 0, 0, 1} {
		if got := math.Float32frombits(binary.LittleEndian.Uint32(r.instData[i*instanceStride+20:])); got != want {
			t.Fatal("red channel", i, got)
		}
	}
	if p.Billboards[1].Layer != 1 {
		t.Fatal("mutated shared packet")
	}
}
