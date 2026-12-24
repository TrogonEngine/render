package render

import (
	"encoding/binary"
	"errors"
	"slices"
	"testing"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

func TestJointBuffer(t *testing.T) {
	r, d := newRenderer(t, null.Config{}, Config{ShadowSize: 64, ProbeSize: 16})
	defer closeAll(t, r, d)
	stage := &stagingDevice{Device: r.dev, r: r}
	r.dev = stage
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
	// fill gives each of n characters a palette of its own, of 45 to 51
	// joints, so that they are packed at odd places.
	p := packet([]gfx.MeshID{id}, 1500)
	all := p.Instances
	fill := func(n int) {
		p.Palettes, p.Joints, p.Instances = p.Palettes[:0], p.Joints[:0], all[:n]
		for i := range p.Instances {
			at, joints := p.AddPalette(45 + i%7)
			for j := range joints {
				joints[j] = mgl32.Translate3D(0, float32(i), float32(j))
			}
			p.Instances[i].Palette = at
		}
	}
	draw := func() {
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
	}
	for _, n := range []int{1, 64, 1000, 3} {
		fill(n)
		draw()
		if s := r.Stats(); s.JointOverflows != 0 || s.PoseSamples != n || len(r.batches) != 1 || r.batches[0].count != uint32(n) {
			t.Fatalf("%d characters: %d overflows, batches %+v", n, s.JointOverflows, r.batches)
		}
		for j, i := range r.order {
			first := binary.LittleEndian.Uint32(r.instData[j*instanceStride+84:])
			want := matrixBytes(mgl32.Translate3D(0, float32(i), 44))
			if got := stage.data[(first+44)*jointStride:][:jointStride]; string(got) != string(want) {
				t.Fatalf("%d characters: instance %d has the joints of another", n, i)
			}
		}
	}
	if d.Bytes(r.shared.joints.Resource()) < 1000*45*jointStride {
		t.Fatal("the joint buffer did not grow")
	}
	fill(1000)
	draw()
	if a := testing.AllocsPerRun(20, draw); a != 0 {
		t.Fatal("steady allocations", a)
	}

	// Past the limit characters are left out and counted.
	fill(1500)
	fits := 0
	for _, pal := range p.Palettes {
		if pal.First+pal.Count <= gfx.MaxFrameJoints {
			fits++
		}
	}
	draw()
	if s := r.Stats(); fits == 1500 || s.JointOverflows != uint64(1500-fits) || len(r.order) != fits {
		t.Fatalf("%d of 1500 characters fit: %d drawn, %d overflows", fits, len(r.order), s.JointOverflows)
	}

	fill(2)
	for name, edit := range map[string]func(){
		"a short palette":       func() { p.Palettes[0].Count = 44 },
		"no palette":            func() { p.Instances[0].Palette = 0 },
		"an unknown palette":    func() { p.Instances[0].Palette = 3 },
		"an empty palette":      func() { p.Palettes[1].Count = 0 },
		"a palette too large":   func() { p.Palettes[0].Count = gfx.MaxPaletteJoints + 1 },
		"a palette past joints": func() { p.Palettes[1].First = 1 << 31 },
	} {
		fill(2)
		if edit(); r.prepareInstances(p) == nil {
			t.Errorf("accepted %s", name)
		}
	}
}

func matrixBytes(m mgl32.Mat4) []byte {
	b := make([]byte, jointStride)
	putFloats(b, m[:])
	return b
}

// A skinned mesh draws the level that a rigid one draws at the same place,
// unless its joints stretch it or bring it nearer.
func TestSkinnedLevels(t *testing.T) {
	r, d := newRenderer(t, null.Config{}, Config{ShadowSize: 64, ProbeSize: 16})
	defer closeAll(t, r, d)
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	rigid := lodMesh(true)
	skinned := lodMesh(true)
	skinned.Skin = make([]gfx.Influence, 3)
	for i := range skinned.Skin {
		skinned.Skin[i] = gfx.Influence{Joints: [4]uint16{uint16(i % 2)}, Weights: [4]float32{1}}
	}
	ids := make([]gfx.MeshID, 2)
	for i, m := range []*gfx.MeshData{rigid, skinned} {
		var err error
		if ids[i], err = r.CreateMesh(m); err != nil {
			t.Fatal(err)
		}
	}
	p := packet(ids, 2)
	at, joints := p.AddPalette(2)
	p.Instances[1].Palette = at
	levels := func(far float32, a, b mgl32.Mat4) (uint8, uint8) {
		joints[0], joints[1] = a, b
		for i := range p.Instances {
			p.Instances[i].Transform = mgl32.Translate3D(0, 0, -far)
		}
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
		return r.instLOD[0], r.instLOD[1]
	}
	rest := mgl32.Ident4()
	seen := map[uint8]bool{}
	for far := float32(1); far < 200; far *= 1.1 {
		want, got := levels(far, rest, rest)
		if seen[want] = true; got != want {
			t.Fatalf("at %v m: level %d, and %d for a rigid mesh", far, got, want)
		}
		if _, big := levels(far, rest, mgl32.Scale3D(3, 3, 3)); big > want {
			t.Fatalf("at %v m: level %d when stretched, %d at rest", far, big, want)
		}
	}
	if len(seen) != 3 {
		t.Fatal("not every level was seen", seen)
	}
	if want, near := levels(150, rest, mgl32.Translate3D(0, 0, 149)); want == 0 || near != 0 {
		t.Fatalf("a hand held to the camera is drawn at level %d", near)
	}
}

func skinnedCrowd(t testing.TB, count int) (*Renderer, *gfx.FramePacket) {
	t.Helper()
	r, d := newRenderer(t, null.Config{}, Config{ShadowSize: 64, ProbeSize: 16})
	t.Cleanup(func() { closeAll(t, r, d) })
	const jointCount = 64
	data := cube()
	data.Skin = make([]gfx.Influence, 3)
	for i := range data.Skin {
		data.Skin[i] = gfx.Influence{Joints: [4]uint16{jointCount - 1, 0}, Weights: [4]float32{.5, .5}}
	}
	id, err := r.CreateMesh(data)
	if err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{id}, count)
	for i := range p.Instances {
		idx, joints := p.AddPalette(jointCount)
		p.Instances[i].Palette = idx
		for j := range joints {
			joints[j] = mgl32.HomogRotate3DY(float32(i+j) * .03)
			joints[j][13] = float32(j) * .01
		}
	}
	if err := r.prepareInstances(p); err != nil {
		t.Fatal(err)
	}
	return r, p
}

// Compare the sphere passed to shadow culling with the full matrix
// calculation for joints with rotation, reflection and nonuniform stretch.
func TestSkinnedShadowBounds(t *testing.T) {
	r, p := skinnedCrowd(t, 32)
	m, _ := r.meshes.Get(meshHandle(p.Instances[0].Mesh))
	for j := range p.Joints {
		p.Joints[j] = p.Joints[j].Mul4(mgl32.Scale3D(float32(j%7)-3, float32(j%11)*.3, float32(j%5)-2))
	}
	if err := r.prepareInstances(p); err != nil {
		t.Fatal(err)
	}
	for i, pal := range p.Palettes {
		radius := m.radius
		for _, joint := range p.Joints[pal.First:][:pal.Count] {
			delta := joint.Mul4x1(m.center.Vec4(1)).Vec3().Sub(m.center)
			radius = max(radius, delta.Len()+m.radius*maxScale(joint))
		}
		center := p.Instances[i].Transform.Mul4x1(m.center.Vec4(1)).Vec3()
		if want := center.Vec4(radius); r.spheres[i] != want {
			t.Fatalf("instance %d: got %v, want %v", i, r.spheres[i], want)
		}
	}
}

// Exercise the whole preparation path, including joint packing, culling
// bounds and batching, with independent palettes for a crowd.
func BenchmarkPrepareSkinnedCrowd(b *testing.B) {
	r, p := skinnedCrowd(b, 512)
	b.ReportAllocs()
	for b.Loop() {
		if err := r.prepareInstances(p); err != nil {
			b.Fatal(err)
		}
	}
	if len(r.order) != len(p.Instances) {
		b.Fatalf("prepared %d of %d instances", len(r.order), len(p.Instances))
	}
}

// All three paths append deformation flags after the material's features.
// Adding a material bit must never silently select it instead of a pose.
func TestDeformationFeatureKeys(t *testing.T) {
	r, d := newRenderer(t, null.Config{}, Config{ShadowSize: 64, ProbeSize: 16})
	defer closeAll(t, r, d)
	if err := r.registerMorphs(); err != nil {
		t.Fatal(err)
	}
	for _, b := range builtinPrograms() {
		if !b.mesh || b.name == errorShader {
			continue
		}
		check := func(k gfx.PipelineKey, flags ...string) {
			t.Helper()
			features := r.cache.programs[k.Shader].src.Features
			var got []string
			for i, name := range features {
				if k.Features&(1<<i) != 0 {
					got = append(got, name)
				}
			}
			if !slices.Equal(got, flags) || k.Features>>len(features) != 0 {
				t.Errorf("%s mask %b selects %v, want %v", k.Shader, k.Features, got, flags)
			}
		}
		base := gfx.PipelineKey{Shader: b.name}
		check(r.skinKey(base), "SKINNED")
		check(r.morphKey(base, false), "MORPHED")
		check(r.morphKey(base, true), "SKINNED", "MORPHED")
	}
}

func TestJointBufferBindingLimit(t *testing.T) {
	for _, size := range []uint32{minJoints - 1, minJoints + 3} {
		for _, binding := range []bool{true, false} {
			r, d := newRenderer(t, null.Config{}, Config{ShadowSize: 64, ProbeSize: 16})
			defer closeAll(t, r, d)
			limit := uint64(size)*jointStride + jointStride - 1
			if binding {
				r.limits.MaxStorageBufferBindingSize = limit
			} else {
				r.limits.MaxBufferSize = limit
			}
			if err := r.ensureJointBuffer(size); err != nil {
				t.Fatal(err)
			}
			original := r.shared.joints
			if got := d.Bytes(original.Resource()); got != uint64(size)*jointStride || r.shared.jointCap != size {
				t.Fatalf("joint buffer %d bytes, capacity %d, want %d matrices", got, r.shared.jointCap, size)
			}
			if err := r.ensureJointBuffer(size + 1); !errors.Is(err, gfx.ErrUnsupported) || r.shared.joints != original {
				t.Fatalf("oversized palette replaced buffer or returned wrong error: %v", err)
			}
		}
	}
}
