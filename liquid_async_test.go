package render

import (
	"bytes"
	"slices"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/testscene"
)

// readableAsync is a device with a second queue whose buffers can be read.
type readableAsync struct {
	readableStorage
	gfx.AsyncDevice
}

func (d readableAsync) CreateBuffer(desc *gfx.BufferDesc) (gfx.BufferID, error) {
	return d.readableStorage.CreateBuffer(desc)
}

// On the second queue a liquid moves as on the first. Each frame draws all of
// the step before the last, and the last once nothing moves any more.
func TestVulkanLiquidAsync(t *testing.T) {
	block := LiquidStep{Reset: true, Seconds: 1. / 60, Blocks: []LiquidBlock{{Min: mgl32.Vec3{-1, -1, -6}, Max: mgl32.Vec3{.2, .8, -5}}}}
	var shots [2][]mgl32.Vec3
	var center [2]mgl32.Vec3
	for i, async := range []bool{false, true} {
		s := volumeStage(t, Config{AsyncCompute: async})
		if dev, ok := s.r.dev.(gfx.AsyncDevice); ok && s.r.dev.Caps().Features.Has(gfx.FeatureAsyncCompute) {
			s.r.dev = readableAsync{readableStorage{dev}, dev}
		} else {
			t.Skip("the device has no second queue")
		}
		s.p.Instances = []gfx.Instance{{Mesh: s.mesh(testscene.CubeMesh()), Material: s.unlit(mgl32.Vec4{1, 1, 1, 1}), Color: mgl32.Vec4{1, 1, 1, 1},
			Transform: mgl32.Translate3D(0, 0, -12).Mul4(mgl32.Scale3D(30, 30, .05))}}
		l := s.liquid(LiquidConfig{Min: mgl32.Vec3{-1, -1, -6}, Max: mgl32.Vec3{1, 1, -5}, Particles: 40000})
		if (l.async.dev != nil) != async {
			t.Fatal("the second queue is", l.async.dev, "with the option", async)
		}
		read := func(b gfx.BufferID) []byte {
			data := make([]byte, l.used*16)
			if err := s.r.dev.(readableAsync).readableStorage.Device.(gfx.BufferReader).ReadBuffer(b, 0, data); err != nil {
				t.Fatal(err)
			}
			return data
		}
		s.settle(1)
		l.used = 1
		l.Append(s.p)
		l.used = 0
		s.settle(4) // builds what draws liquids
		var before []byte
		for tick := range 30 {
			step := LiquidStep{Seconds: 1. / 60}
			if tick == 0 {
				step = block
			}
			if err := l.Step(step); err != nil {
				t.Fatal(err)
			}
			if tick > 0 && tick < 6 {
				if shown, _ := l.shown(); async != bytes.Equal(read(shown), before) {
					t.Fatal("a frame draws another step at tick", tick)
				}
			}
			if tick < 6 {
				before = read(l.place)
			}
			if err := s.r.Render(s.p); err != nil {
				t.Fatal(err)
			}
			if s.r.liquids.late != async {
				t.Fatal("late", s.r.liquids.late)
			}
		}
		if shown, used := l.shown(); used != l.used || !bytes.Equal(read(shown), read(l.place)) {
			t.Fatal("the last step does not show")
		}
		shots[i] = slices.Clone(s.settle(8))
		for _, p := range l.particlesIn(t, read(l.place)) {
			center[i] = center[i].Add(p.Vec3())
		}
		center[i] = center[i].Mul(1 / float32(l.used))
		if err := l.Close(); err != nil || s.r.liquids.bytes != 0 {
			t.Fatal("leak", err, s.r.liquids.bytes)
		}
	}
	if d := center[0].Sub(center[1]).Len(); d > .002 {
		t.Error("the centre of the liquid is", d, "m away")
	}
	var sum float32
	for i, a := range shots[0] {
		sum += a.Sub(shots[1][i]).Len()
	}
	if mean := sum / float32(len(shots[0])); mean > .02 {
		t.Error("the pictures differ by", mean)
	}
}
