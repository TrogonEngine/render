package render

import (
	"bytes"
	"encoding/binary"
	"math"
	"testing"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

// Match the streamed mountain grid in Canopy Flight. The null device isolates
// mesh preparation from driver and GPU transfer time.
func BenchmarkStreamRidge(b *testing.B) {
	const w, h = 331, 322
	m := gfx.MeshData{Label: "ridge", Format: gfx.MeshPosNormalUVTangent, Vertices: make([]float32, w*h*12), Indices: make([]uint32, 0, (w-1)*(h-1)*6)}
	for y := range h {
		for x := range w {
			i := uint32(y*w + x)
			v := m.Vertices[i*12:]
			v[0], v[1], v[2], v[4] = float32(x), float32(i%97), -float32(y), 1
			if x > 0 && y > 0 {
				a := i - w - 1
				m.Indices = append(m.Indices, a, a+1, i, a, i, i-1)
			}
		}
	}
	dev := null.New(null.Config{})
	r, err := New(dev, Config{DisableRayTracing: true})
	if err != nil {
		b.Fatal(err)
	}
	defer r.Close()
	b.ReportAllocs()
	for b.Loop() {
		id, err := r.CreateMesh(&m)
		if err != nil {
			b.Fatal(err)
		}
		if err = r.DestroyMesh(id); err != nil {
			b.Fatal(err)
		}
		r.deletion.collect(dev.Completed(), r.release, r.releaseFailed)
	}
}

func TestMeshUploadEncoding(t *testing.T) {
	words := []uint32{0, 0x80000000, 0x7fc10002, 0x01234567, 0xffffffff}
	values := make([]float32, len(words))
	var want []byte
	for i, v := range words {
		values[i] = math.Float32frombits(v)
		want = binary.LittleEndian.AppendUint32(want, v)
	}
	for _, data := range [][]byte{floatBytes(values), uint32Bytes(words)} {
		if !bytes.Equal(data, want) || cap(data) != len(data) {
			t.Fatalf("bad upload %x, capacity %d", data, cap(data))
		}
	}
	if len(floatBytes(nil))+len(uint32Bytes(nil)) != 0 {
		t.Fatal("expected empty upload")
	}
}

func TestExtendBoundsIEEE(t *testing.T) {
	vals := []float32{-1, 0, math.Float32frombits(1 << 31), 1, float32(math.Inf(-1)), float32(math.Inf(1)), float32(math.NaN())}
	for _, a := range vals {
		for _, b := range vals {
			if math.Float32bits(extendMin(a, b)) != math.Float32bits(min(a, b)) || math.Float32bits(extendMax(a, b)) != math.Float32bits(max(a, b)) {
				t.Fatalf("bounds differ for %x, %x", math.Float32bits(a), math.Float32bits(b))
			}
		}
	}
}
