package render

import (
	"encoding/binary"
	"testing"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

func TestJointBuffer(t *testing.T) {
	r, d := newRenderer(t, null.Config{}, Config{ShadowSize: 64, ProbeSize: 16})
	defer closeAll(t, r, d)
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	data := cube()
	data.Skin = make([]gfx.Influence, 3)
	if _, err := r.CreateMesh(data); err == nil {
		t.Fatal("accepted empty weights")
	}
	for i := range data.Skin {
		data.Skin[i] = gfx.Influence{Joints: [4]uint16{0, 44, 7, 13}, Weights: [4]float32{.4, .3, .2, .1}}
	}
	id, err := r.CreateMesh(data)
	if err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{id}, 65)
	p.Palettes = make([]gfx.Palette, 65)
	for i := range p.Palettes {
		pal := &p.Palettes[i]
		pal.Count = 45
		for j := range pal.Matrices[:pal.Count] {
			pal.Matrices[j] = mgl32.Translate3D(0, float32(i), 0)
		}
		p.Instances[i].Palette = uint32(i + 1)
	}
	p.Palettes = p.Palettes[:64]
	p.Instances = p.Instances[:64]
	draw := func() {
		if err := r.Render(p); err != nil {
			panic(err)
		}
	}
	draw()
	if r.Stats().JointOverflows != 0 || len(r.batches) != 1 || r.batches[0].count != 64 {
		t.Fatal("lost skinned instances", r.batches)
	}
	for j := range 64 {
		if got := binary.LittleEndian.Uint32(r.instData[j*instanceStride+84:]); got != uint32(j*gfx.MaxPaletteJoints) {
			t.Fatal(j, got)
		}
	}
	if a := testing.AllocsPerRun(20, draw); a != 0 {
		t.Fatal("steady allocations", a)
	}
	p.Palettes = p.Palettes[:65]
	p.Instances = p.Instances[:65]
	draw()
	if r.Stats().JointOverflows != 1 || len(r.order) != 64 {
		t.Fatal("overflow handling")
	}
	p.Palettes[0].Count = 44
	if err := r.prepareInstances(p); err == nil {
		t.Fatal("accepted short palette")
	}
	p.Reset()
	if len(p.Palettes) != 0 {
		t.Fatal("stale palettes")
	}
}
