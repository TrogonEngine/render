package render

import (
	"bytes"
	"encoding/binary"
	"errors"
	"slices"
	"testing"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

type rejectCasterBuffer struct{ gfx.Device }

func (d rejectCasterBuffer) CreateBuffer(desc *gfx.BufferDesc) (gfx.BufferID, error) {
	if desc.Label == "shadow.instances" {
		return 0, errors.New("no space for compact shadow instances")
	}
	return d.Device.CreateBuffer(desc)
}

func TestDepthSubmeshes(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, dev)
	data := cube()
	data.Indices = slices.Repeat(data.Indices, 4)
	data.Submeshes = []gfx.IndexRange{{Count: 3}, {First: 3, Count: 3}, {First: 6, Count: 3}}
	data.Skin = make([]gfx.Influence, 3)
	for i := range data.Skin {
		data.Skin[i].Weights[0] = 1
	}
	id, err := r.CreateMesh(data)
	if err != nil {
		t.Fatal(err)
	}
	material := func(mask, noCast bool) gfx.MaterialID {
		d := defaultMaterialDesc()
		if mask {
			d.Alpha = gfx.AlphaMask
		}
		d.NoCastShadows = noCast
		mat, err := r.CreateMaterial(&d)
		if err != nil {
			t.Fatal(err)
		}
		return mat
	}
	opaque, mask, noShadow := material(false, false), material(true, false), material(false, true)
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{id}, 3)
	p.Sun.Shadows = true
	for range 2 {
		_, joints := p.AddPalette(1)
		joints[0] = mgl32.Ident4()
	}
	for i := range p.Instances {
		in := &p.Instances[i]
		in.Submesh = uint32(i)
		in.Palette = 1
		in.Transform = mgl32.Translate3D(0, 0, -3)
		in.Color[0] = float32(i) / 2
	}
	p.Instances[1].Material = opaque
	original := p.Instances[1]
	check := func(want int) {
		t.Helper()
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
		if len(r.depthBatches) != want || len(r.batches) != 3 {
			t.Fatal("unexpected depth or colour batches", r.depthBatches, r.batches)
		}
	}
	check(1)
	var joined, separate int
	for _, c := range dev.LastSubmit().Cmds {
		if c.Op != gfx.OpDrawIndexed {
			continue
		}
		switch c.Count {
		case 9:
			joined++
		case 3:
			separate++
		default:
			t.Fatal("unexpected indices", c)
		}
	}
	if joined != 1+r.cfg.Cascades || separate != 3 {
		t.Fatal(joined, separate)
	}
	d := defaultMaterialDesc()
	d.DoubleSided = true
	sheet, err := r.CreateMaterial(&d)
	if err != nil {
		t.Fatal(err)
	}
	for _, mat := range []gfx.MaterialID{mask, noShadow, sheet} {
		p.Instances[1].Material = mat
		check(3)
	}
	p.Instances[1] = original
	p.Instances[1].Palette = 2
	check(3)
	p.Instances[1] = original
	p.Instances[1].Transform[12] += .01
	check(3)
	p.Instances[1] = original
	m, _ := r.meshes.Get(meshHandle(id))
	m.submeshes[1].First = 9 // disjoint
	check(3)
	m.submeshes[1].First = 0 // overlapping
	check(3)
}

// Two skinned characters of one mesh: each part's batch holds both, and
// their parts join into one depth batch of two instances.
func TestDepthSubmeshesOfSeveralInstances(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, dev)
	data := cube()
	data.Indices = slices.Repeat(data.Indices, 4)
	data.Submeshes = []gfx.IndexRange{{Count: 3}, {First: 3, Count: 3}, {First: 6, Count: 3}}
	data.Skin = make([]gfx.Influence, 3)
	for i := range data.Skin {
		data.Skin[i].Weights[0] = 1
	}
	id, err := r.CreateMesh(data)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{id}, 6)
	for range 2 {
		_, joints := p.AddPalette(1)
		joints[0] = mgl32.Ident4()
	}
	for i := range p.Instances {
		in := &p.Instances[i]
		in.Submesh = uint32(i % 3)
		in.Palette = uint32(1 + i/3)
		in.Transform = mgl32.Translate3D(float32(i/3), 0, -3)
	}
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	if len(r.batches) != 3 || len(r.depthBatches) != 1 || r.depthBatches[0].count != 2 || r.depthBatches[0].extraParts != 2 {
		t.Fatal("unexpected depth or colour batches", r.depthBatches, r.batches)
	}
	// The second character's last part moves apart: nothing joins with it.
	p.Instances[5].Transform[12] += .01
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	if len(r.depthBatches) != 2 {
		t.Fatal("joined parts of instances that differ", r.depthBatches)
	}
}

func TestCollapsedRigidInstance(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, dev)
	id, err := r.CreateMesh(cube())
	if err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{id}, 3)
	p.Instances[0].Transform = mgl32.Scale3D(0, 0, 0)
	p.Instances[1].Transform = mgl32.Scale3D(1, 1, 0)
	p.Instances[2].Transform = mgl32.Mat4{1: 1, 6: 1, 8: 1, 15: 1}
	if err := r.prepareInstances(p); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(r.order, []int32{1, 2}) || binary.LittleEndian.Uint32(r.instData[88:]) != 2 {
		t.Fatal("lost planar geometry or original picking identity", r.order)
	}
}

func TestShadowCompaction(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, dev)
	data := cube()
	data.Skin = make([]gfx.Influence, 3)
	for i := range data.Skin {
		data.Skin[i].Weights[0] = 1
	}
	id, err := r.CreateMesh(data)
	if err != nil {
		t.Fatal(err)
	}
	d := defaultMaterialDesc()
	d.Alpha = gfx.AlphaMask
	mat, err := r.CreateMaterial(&d)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{id}, 259)
	p.Sun.Shadows = true
	p.Views = append(p.Views, p.Views[0])
	for range 2 {
		_, joints := p.AddPalette(1)
		joints[0] = mgl32.Ident4()
	}
	for i := range p.Instances {
		in := &p.Instances[i]
		in.Material = mat
		in.Palette = 1
		in.Transform = mgl32.Translate3D(5000, 0, 5000)
	}
	p.Instances[0].Transform = mgl32.Translate3D(0, 0, -3)
	last := &p.Instances[len(p.Instances)-1]
	last.Transform = mgl32.Translate3D(.1, 0, -3)
	last.Palette = 2
	last.Color[3] = .3
	draw := func() {
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
	}
	draw()
	draw()
	check := func() {
		t.Helper()
		want := len(p.Views) * r.cfg.Cascades
		if len(r.casters.data) != want*2*instanceStride {
			t.Fatal("compacted size", len(r.casters.data))
		}
		bindings := 0
		for _, c := range dev.LastSubmit().Cmds {
			if c.Op == gfx.OpSetVertexBuffer && c.Slot == 1 && c.ID == uint64(r.casters.buf) {
				if c.Offset != uint64(bindings*2*instanceStride) {
					t.Fatal("overwritten shadow data", c)
				}
				bindings++
			}
		}
		if bindings != want {
			t.Fatal("missing shadow draws", bindings)
		}
		for i := range want {
			for j, k := range []int{0, len(p.Instances) - 1} {
				a, b := (i*2+j)*instanceStride, k*instanceStride
				if !bytes.Equal(r.casters.data[a:a+instanceStride], r.instData[b:b+instanceStride]) {
					t.Fatal("lost transform, tint, palette or picking ID", i, j)
				}
			}
		}
	}
	check()
	last.Transform[12] += .02
	last.Color[3] = .65
	draw()
	check()
	if allocs := testing.AllocsPerRun(20, draw); allocs != 0 {
		t.Fatal("steady allocations", allocs)
	}
	// Fill the entire stream in cascade zero. All remaining layers,
	// including the second view, must use the original two runs.
	for len(p.Instances) < casterCapacity+257 {
		p.Instances = append(p.Instances, p.Instances[0])
	}
	draw()
	if len(r.casters.data) != casterCapacity*instanceStride ||
		!bytes.Equal(r.casters.data[:instanceStride], r.instData[:instanceStride]) ||
		!bytes.Equal(r.casters.data[instanceStride:], r.instData[258*instanceStride:]) {
		t.Fatal("overflow overwrote compacted casters")
	}
	var shadow bool
	var draws, instances int
	for _, c := range dev.LastSubmit().Cmds {
		switch c.Op {
		case gfx.OpBeginPass:
			shadow = dev.LastSubmit().Passes[c.Index].Depth.Target == r.shared.shadowMap
		case gfx.OpDrawIndexed:
			if shadow {
				draws++
				instances += int(c.Instances)
			}
		}
	}
	layers := len(p.Views) * r.cfg.Cascades
	if draws != 2*layers-1 || instances != casterCapacity*layers {
		t.Fatal("incomplete direct fallback", draws, instances)
	}
}

func TestPrewarmMaterials(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{NoBackgroundPrewarm: true})
	defer closeAll(t, r, dev)
	for _, alpha := range []gfx.AlphaMode{gfx.AlphaOpaque, gfx.AlphaMask} {
		desc := defaultMaterialDesc()
		desc.DoubleSided, desc.Alpha = true, alpha
		id, err := r.CreateMaterial(&desc)
		if err != nil {
			t.Fatal(err)
		}
		if err := r.PrewarmMaterials(); err != nil {
			t.Fatal(err)
		}
		for _, key := range []gfx.PipelineKey{r.defMat.depthKey(false), r.sceneKey(r.defMat.lit, true)} {
			if _, ok := r.cache.peek(mirrorKey(key)); !ok {
				t.Fatalf("missing mirrored %s at start", key.Shader)
			}
		}
		m, _ := r.material(id)
		for _, key := range append(m.keys(), m.depthKey(true), shadowKey(true), r.sceneKey(m.lit, true)) {
			if _, ok := r.cache.peek(key); !ok {
				t.Fatalf("missing %s at start", key.Shader)
			}
		}
	}
}
