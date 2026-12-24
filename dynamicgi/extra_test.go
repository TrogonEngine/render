package dynamicgi

import (
	"math"
	"testing"

	"github.com/trogonengine/core/contracts/gfx"
)

// Meshes with a second UV set and vertex colours give the GI textures
// their first UV set, as standard meshes do.
func TestExtraLayoutUVs(t *testing.T) {
	m := &gfx.MeshData{Format: gfx.MeshPosNormalUVTangentUV1Color, Indices: []uint32{0, 1, 2}}
	for v := range 3 {
		m.Vertices = append(m.Vertices, float32(v), 0, 0, 0, 0, 1, float32(v)/4, .5, 1, 0, 0, 1, 9, 9, 1, 1, 1, 1)
	}
	var tab textureTable
	off, err := tab.addUVs(m, 0)
	if err != nil {
		t.Fatal(err)
	}
	for v := range 3 {
		if u, w := math.Float32frombits(tab[off+uint32(2*v)]), math.Float32frombits(tab[off+uint32(2*v)+1]); u != float32(v)/4 || w != .5 {
			t.Errorf("vertex %d: UV %v %v", v, u, w)
		}
	}
}
