package render

import (
	"encoding/binary"
	"hash/crc32"
	"math/rand/v2"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
)

func forestBounds(n int) bvhBuilder {
	rng := rand.New(rand.NewPCG(131, 73))
	b := bvhBuilder{lo: make([]mgl32.Vec3, n), hi: make([]mgl32.Vec3, n)}
	for i := range n {
		p := mgl32.Vec3{float32(i%129) * 8, rng.Float32() * 80, float32(i/129) * 8}
		d := mgl32.Vec3{2, 4, 2}
		b.lo[i], b.hi[i] = p.Sub(d), p.Add(d)
	}
	return b
}

func TestForestBVHLayout(t *testing.T) {
	b := forestBounds(23736)
	b.build(16)
	h := crc32.NewIEEE()
	h.Write(appendNodes(nil, b.nodes, nil))
	if err := binary.Write(h, binary.LittleEndian, b.order); err != nil {
		t.Fatal(err)
	}
	// GPU node bytes and primitive order from the exhaustive bin scan.
	if got := h.Sum32(); got != 0xd729beec {
		t.Fatalf("forest layout changed: %08x", got)
	}
}
func BenchmarkForestBVH(b *testing.B) {
	src := forestBounds(23736)
	b.ReportAllocs()
	for b.Loop() {
		tree := src
		tree.build(16)
	}
}
