package render

import (
	"bytes"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

func TestOceanRowEquivalence(t *testing.T) {
	r, d := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, d)
	o, err := r.NewOcean(OceanConfig{Grid: 68, Radius: 123, Workers: 4})
	if err != nil {
		t.Fatal(err)
	}
	defer o.Close()
	f := OceanFrame{Center: mgl32.Vec3{4, 2, 5}, Seconds: 7.51,
		Bed:       func(x, z float32) float32 { return x*.03 - z*.04 },
		Waterline: func(x, z float32) float32 { return x*x + z*z - 1 },
		Wakes:     []Wake{{Position: mgl32.Vec2{2, 1}, Velocity: mgl32.Vec2{-2, 1}, Radius: .65, Amplitude: .1, Age: 2}}}
	var p gfx.FramePacket
	if err = o.Append(&p, f); err != nil {
		t.Fatal(err)
	}
	want := bytes.Clone(o.data)
	o.workers = 1
	if err = o.Append(&p, f); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(want, o.data) {
		t.Fatal("workers changed the surface")
	}
}

func TestWindShadowDeadline(t *testing.T) {
	r, d := newRenderer(t, null.Config{}, Config{VirtualShadows: true, WindShadowFrames: 2, Cascades: 1})
	defer closeAll(t, r, d)
	s := &r.shadowCache
	s.beginWind(r)
	box := shadowBox{half: mgl32.Vec3{1, 1, 1}}
	for i := range 3 {
		s.layers[i] = shadowLayer{valid: true, vp: mgl32.Ident4()}
	}
	s.testChanged(s.layers[:], []shadowBox{box}, true)
	if s.layers[0].valid || !s.layers[1].valid || s.layers[1].windDue != 2 || s.layers[2].windDue != 2 {
		t.Fatal("wrong wind phase")
	}
	s.testChanged(s.layers[2:3], []shadowBox{box}, false)
	if s.layers[2].valid {
		t.Fatal("deferred rigid motion")
	}
	r.stats.Frames++
	s.beginWind(r)
	if s.layers[1].valid {
		t.Fatal("missed pending redraw when wind stopped")
	}
}

func TestShadowLODSplitAndMerge(t *testing.T) {
	r, d := newRenderer(t, null.Config{}, Config{VirtualShadows: true, Cascades: 1})
	defer closeAll(t, r, d)
	p := pagedSpotScene(t, r, 1)
	id, err := r.CreateMesh(lodMesh(false))
	if err != nil {
		t.Fatal(err)
	}
	p.Instances[0].Mesh = id
	p.Instances[0].Transform = mgl32.Translate3D(0, 0, -15)
	far := p.Instances[0]
	far.Transform = mgl32.Translate3D(100, 0, -3)
	p.Instances = append(p.Instances, far)
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	if len(r.depthBatches) != 2 {
		t.Fatal("expected two LODs", r.depthBatches)
	}
	for _, height := range []uint32{144, 32} {
		p.Views[0].Height = height
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
		if r.ShadowCacheStats().Reused == 0 {
			t.Fatal("distant transition invalidated the local light", r.depthBatches)
		}
	}
}

func TestOceanCalmKeepsSwellAndPhase(t *testing.T) {
	r, d := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, d)
	o, err := r.NewOcean(OceanConfig{Grid: 32, Workers: 3})
	if err != nil {
		t.Fatal(err)
	}
	defer o.Close()
	var p gfx.FramePacket
	var want []byte
	for i, calm := range []float32{0, 1, 0, -1, 1.1} {
		err := o.Append(&p, OceanFrame{Seconds: 1.3, Calm: calm})
		if (err != nil) != (i > 2) {
			t.Fatal(calm, err)
		}
		if i > 2 {
			continue
		}
		if h, ok := o.HeightAt(0, 0); !ok || h == 0 {
			t.Fatal("lost swell", h)
		}
		if i == 1 {
			if bytes.Equal(o.data, want) || p.Instances[i].Color[3] > .3 {
				t.Fatal("unchanged chop")
			}
		}
		if i == 0 {
			want = bytes.Clone(o.data)
		}
		if i == 2 && !bytes.Equal(o.data, want) {
			t.Fatal("waves lost phase")
		}
	}
}

func TestWindShadowRootAndCoverage(t *testing.T) {
	var buf [instanceStride]byte
	inst := gfx.Instance{Transform: mgl32.Translate3D(2, 3, -4), Color: mgl32.Vec4{.1, .3, .4, 1}}
	putInstanceBase(&buf, &inst)
	inst.Transform = inst.Transform.Mul4(mgl32.HomogRotate3DZ(.1))
	if !fixedWindRoot(&inst, &buf) {
		t.Fatal("lost stationary pivot")
	}
	for _, v := range []*float32{&inst.Transform[12], &inst.Transform[13], &inst.Transform[14], &inst.Color[3], &inst.Fade} {
		old := *v
		*v += .001
		if fixedWindRoot(&inst, &buf) {
			t.Fatal("ignored translation or coverage change")
		}
		*v = old
	}
}
