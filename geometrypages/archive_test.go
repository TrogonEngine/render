package geometrypages

import (
	"bytes"
	"errors"
	"os"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
	"github.com/trogonengine/render/wgpu"
)

func TestPageArchive(t *testing.T) {
	src := grid(24)
	n := uint32(len(src.Indices) / 2)
	src.Submeshes = []gfx.IndexRange{{Count: n}, {First: n, Count: n}}
	var a, b bytes.Buffer
	for _, out := range []*bytes.Buffer{&a, &b} {
		if err := Bake(out, src, 8192); err != nil {
			t.Fatal(err)
		}
	}
	if !bytes.Equal(a.Bytes(), b.Bytes()) {
		t.Fatal("non deterministic bake")
	}
	ids := []gfx.MaterialID{42, 91}
	h, err := Partition(src, 8192, ids)
	if err != nil {
		t.Fatal(err)
	}
	open := func(data []byte) (*Archive, error) { return OpenArchive(bytes.NewReader(data), int64(len(data)), ids) }
	f, err := open(a.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(f.Pages, h.Pages) || f.Roots != h.Roots {
		t.Fatal("material or error bounds changed")
	}
	for i := range h.Pages {
		actual, err := f.Load(i)
		if err != nil {
			t.Fatal(err)
		}
		ref, _ := h.Load(i)
		if actual.Format != ref.Format || !slices.Equal(actual.Vertices, ref.Vertices) || !slices.Equal(actual.Indices, ref.Indices) {
			t.Fatal("geometry changed", i)
		}
	}
	for _, length := range []int{1, 23, 30, a.Len() - 1} {
		if _, err = open(a.Bytes()[:length]); err == nil {
			t.Fatal("accepted truncation", length)
		}
	}
	data := b.Bytes()
	data[archiveHeader+8] ^= 1
	if _, err = open(data); err == nil {
		t.Fatal("accepted damaged directory")
	}
	data[archiveHeader+8] ^= 1
	data[len(data)-1] ^= 1
	f, err = open(data)
	if err != nil {
		t.Fatal("loaded payloads eagerly", err)
	}
	if _, err = f.Load(0); err != nil {
		t.Fatal(err)
	}
	if _, err = f.Load(len(f.Pages) - 1); err == nil {
		t.Fatal("decoded damaged page")
	}
}

func TestBackgroundPageChange(t *testing.T) {
	c := fixture()
	c.DecodeAhead = 2
	load := c.Load
	started, release := make(chan struct{}), make(chan struct{})
	bad := errors.New("transient load error")
	once := true
	c.Load = func(i int) (*gfx.MeshData, error) {
		if i == 1 && once {
			once = false
			close(started)
			<-release
			return nil, bad
		}
		return load(i)
	}
	s := start(t, device(t, null.New(null.Config{})), c)
	released := false
	defer func() {
		if !released {
			close(release)
		}
	}()
	p := camera(0, 0)
	st, err := s.Append(p, patchBytes)
	if err != nil || st.Drawn != 1 || st.UploadedBytes != 0 || st.Pending == 0 {
		t.Fatal(st, err)
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("worker did not start")
	}
	for range 8 {
		if st, err = s.Append(camera(0, 0), patchBytes); err != nil || st.Drawn != 1 || len(s.decode.active) > 2 {
			t.Fatal(st, err)
		}
	}
	released = true
	close(release)
	failed := false
	for range 500 {
		st, err = s.Append(camera(0, 0), patchBytes)
		if errors.Is(err, bad) {
			failed = true
		} else if err != nil {
			t.Fatal(err)
		}
		if st.Drawn == 0 || st.UploadedBytes > patchBytes || st.Resident > c.Slots || len(s.decode.active) > 2 {
			t.Fatal(st)
		}
		if failed && st.Pending == 0 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if !failed || st.Pending > 0 || st.Drawn < 2 {
		t.Fatal("retry did not converge", failed, st)
	}
	for range 5 {
		if _, err = s.Append(camera(2, 0), patchBytes); err != nil {
			t.Fatal(err)
		}
	}
	if st, err = s.Append(camera(0, 500), patchBytes); err != nil || st.Drawn != 1 || st.Pending != 0 {
		t.Fatal("stale detail after travel", st, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestVulkanArchiveStreaming(t *testing.T) { checkArchiveStreaming(t, gfx.BackendVulkan) }
func TestDX12ArchiveStreaming(t *testing.T)   { checkArchiveStreaming(t, gfx.BackendDX12) }
func TestMetalArchiveStreaming(t *testing.T)  { checkArchiveStreaming(t, gfx.BackendMetal) }

func checkArchiveStreaming(t *testing.T, backend gfx.Backend) {
	if os.Getenv("GOD3_GFX_BACKEND") != string(backend) {
		t.Skipf("select GOD3_GFX_BACKEND=%s", backend)
	}
	dev, err := wgpu.Open(wgpu.Config{Backend: backend, NoFallback: true})
	if err != nil {
		t.Fatal(err)
	}
	r := device(t, dev)
	caps := dev.Caps()
	t.Log(caps.String())
	id, err := r.CreateMaterial(&gfx.MaterialDesc{Features: []string{"UNLIT"}, Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 0, 0, 1}}})
	if err != nil {
		t.Fatal(err)
	}
	if err = r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	if err = r.PrewarmMaterials(); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err = Bake(&buf, grid(16), 8192); err != nil {
		t.Fatal(err)
	}
	a, err := OpenArchive(bytes.NewReader(buf.Bytes()), int64(buf.Len()), []gfx.MaterialID{id})
	if err != nil {
		t.Fatal(err)
	}
	s := start(t, r, a.Config(len(a.Pages), .1, 2))
	pixels := make([]byte, size*size*4)
	for frame := range 128 {
		p := camera(0, 0)
		st, err := s.Append(p, 1536)
		if err != nil || st.UploadedBytes > 1536 || st.Resident > len(a.Pages) {
			t.Fatal(st, err)
		}
		if err = r.Render(p); err != nil {
			t.Fatal(err)
		}
		if err = r.ReadView(0, pixels); err != nil {
			t.Fatal(err)
		}
		for y := 6; y < size-6; y++ {
			for x := 6; x < size-6; x++ {
				if pixels[4*(y*size+x)] < 180 {
					t.Fatalf("hole at frame %d (%d,%d), %+v", frame, x, y, st)
				}
			}
		}
		if st.Pending == 0 {
			if frame < 2 || st.Drawn != 4 || st.Resident != 7 {
				t.Fatal("expected detail transition", st)
			}
			t.Logf("all four leaves visible after %d frames", frame+1)
			return
		}
	}
	t.Fatal("pending uploads")
}

func TestVulkanPageFeedback(t *testing.T) { checkPageFeedback(t, gfx.BackendVulkan) }
func TestDX12PageFeedback(t *testing.T)   { checkPageFeedback(t, gfx.BackendDX12) }
func TestMetalPageFeedback(t *testing.T)  { checkPageFeedback(t, gfx.BackendMetal) }

func checkPageFeedback(t *testing.T, backend gfx.Backend) {
	if os.Getenv("GOD3_GFX_BACKEND") != string(backend) {
		t.Skipf("select GOD3_GFX_BACKEND=%s", backend)
	}
	dev, err := wgpu.Open(wgpu.Config{Backend: backend, NoFallback: true})
	if err != nil {
		t.Fatal(err)
	}
	r := device(t, dev)
	caps := dev.Caps()
	t.Log(caps.String())
	if err = r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	c := fixture()
	c.GPURequests = true
	c.Pages[0].Radius = 2.25
	c.Slots = 3
	s := start(t, r, c)
	id, err := r.CreateMesh(patch(-2, 2))
	if err != nil {
		t.Fatal(err)
	}
	defer r.DestroyMesh(id)
	blocker := gfx.Instance{Mesh: id, Transform: mgl32.Translate3D(0, 0, 2.7), Color: mgl32.Vec4{1, 1, 1, 1}}
	check := func(name string, z float32, blocked, second bool, want int, minErr, maxErr float32) {
		t.Helper()
		var st Stats
		for frame := range 48 {
			p := camera(0, z)
			p.Revision = 1
			if second {
				p.Views = append(p.Views, camera(0, 0).Views[0])
			}
			st, err = s.Append(p, 2*patchBytes)
			if err != nil || st.Drawn < 1 {
				t.Fatal(name, st, err)
			}
			if blocked {
				p.Instances = append(p.Instances, blocker)
			}
			if err = r.Render(p); err != nil {
				t.Fatal(err)
			}
			if s.feedbackReady && st.Drawn == want && s.pixels[0] >= minErr && s.pixels[0] <= maxErr {
				if blocked && st.Resident != 1 {
					t.Fatal("hidden detail fetched", st)
				}
				t.Log(name, frame, st, s.pixels)
				return
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatal(name, st, s.pixels, s.feedbackReady)
	}
	check("blocked", 0, true, false, 1, 0, 0)
	check("revealed", 0, false, false, 2, 77, 79)
	check("far", 500, false, false, 1, .11, .12)
	check("second camera", 500, false, true, 2, 77, 79)
	check("behind", -12, false, false, 1, 0, 0)
	for frame := range 8 {
		p := camera(0, -12)
		p.Revision = 1
		st, err := s.Append(p, 2*patchBytes)
		if err != nil || frame > 4 && st.FeedbackPending {
			t.Fatal("static requests did not stop", st, err)
		}
		if err = r.Render(p); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Millisecond)
	}
	p := camera(0, 0)
	p.Revision = 2
	if err = r.Render(p); err != nil {
		t.Fatal(err)
	}
	if st, err := s.Append(camera(0, 0), 0); err != nil || !st.FeedbackPending {
		t.Fatal("did not resume", st, err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
}

func skinnedGrid() *gfx.MeshData {
	src := grid(16)
	dst := &gfx.MeshData{Format: gfx.MeshPosNormalUVTangentUV1Color, Indices: src.Indices}
	for i := 0; i < len(src.Vertices); i += 12 {
		v := src.Vertices[i : i+12]
		dst.Vertices = append(dst.Vertices, v...)
		dst.Vertices = append(dst.Vertices, 1-v[6], v[7], 1, 1, 1, 1)
		dst.Skin = append(dst.Skin, gfx.Influence{Joints: [4]uint16{1}, Weights: [4]float32{1}})
	}
	return dst
}

func TestPageArchiveSkin(t *testing.T) {
	m := skinnedGrid()
	var out bytes.Buffer
	if err := Bake(&out, m, 16384); err != nil {
		t.Fatal(err)
	}
	a, err := OpenArchive(bytes.NewReader(out.Bytes()), int64(out.Len()), nil)
	if err != nil || a.Roots >= len(a.Pages) {
		t.Fatal("no refinement", err)
	}
	for i := range a.Pages {
		patch, err := a.Load(i)
		if err != nil || patch.Format != m.Format || len(patch.Skin) != len(patch.Vertices)/18 || 104*len(patch.Skin)+4*len(patch.Indices) > a.PageBytes {
			t.Fatal(i, err)
		}
		for j, influence := range patch.Skin {
			v := patch.Vertices[18*j:][:18]
			if influence != m.Skin[0] || v[12] != 1-v[6] || v[13] != v[7] || v[17] != 1 {
				t.Fatal(i, j, "changed attributes")
			}
		}
	}
	m.Skin[0].Weights[0] = 0
	if err = Bake(&out, m, 16384); err == nil {
		t.Fatal("invalid weight accepted")
	}
	c := fixture()
	c.UploadTime = time.Nanosecond
	r := device(t, null.New(null.Config{}))
	s := start(t, r, c)
	st, err := s.Append(camera(0, 0), 4*patchBytes)
	if err != nil || st.UploadedBytes != patchBytes || st.Drawn != 1 {
		t.Fatal("time budget", err, st)
	}
}

func TestVulkanPageInstances(t *testing.T) { checkPageInstances(t, gfx.BackendVulkan) }
func TestDX12PageInstances(t *testing.T)   { checkPageInstances(t, gfx.BackendDX12) }
func TestMetalPageInstances(t *testing.T)  { checkPageInstances(t, gfx.BackendMetal) }

func checkPageInstances(t *testing.T, backend gfx.Backend) {
	if os.Getenv("GOD3_GFX_BACKEND") != string(backend) {
		t.Skipf("select GOD3_GFX_BACKEND=%s", backend)
	}
	dev, err := wgpu.Open(wgpu.Config{Backend: backend, NoFallback: true})
	if err != nil {
		t.Fatal(err)
	}
	r := device(t, dev)
	caps := dev.Caps()
	t.Log(caps.String())
	if err = r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	mat, err := r.CreateMaterial(&gfx.MaterialDesc{Features: []string{"UNLIT"}, Wind: gfx.WindBend{Sway: .01, Bend: .02, Flutter: .03}, Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, 1}}})
	if err != nil {
		t.Fatal(err)
	}
	h, err := Partition(skinnedGrid(), 16384, nil)
	if err != nil {
		t.Fatal(err)
	}
	c := h.Config(len(h.Pages), 1)
	c.GPURequests = true
	c.MotionRadius = 1
	s := start(t, r, c)
	if err = r.PrewarmMaterials(); err != nil {
		t.Fatal(err)
	}
	template := []gfx.Instance{
		{MotionID: 1, Material: mat, Palette: 1, Color: mgl32.Vec4{1, 0, 0, 1}},
		{MotionID: 2, Material: mat, Palette: 2, Color: mgl32.Vec4{0, 1, 0, 1}},
	}
	for i, x := range []float32{-.8, .8} {
		template[i].Transform = mgl32.Translate3D(x, 0, -2).Mul4(mgl32.Scale3D(.32, .32, .32))
	}
	check := func(delta float32, placements []gfx.Instance, wantDetail bool) {
		t.Helper()
		var st Stats
		for frame := range 180 {
			p := camera(0, 0)
			for i := range 2 {
				_, joints := p.AddPalette(2)
				joints[0], joints[1] = mgl32.Ident4(), mgl32.Translate3D(0, delta*float32(i), 0)
			}
			st, err = s.AppendInstances(p, placements, 4096)
			if err != nil || st.UploadedBytes > 4096 || st.Drawn < len(placements) {
				t.Fatal(err, st)
			}
			if s.models[0].MotionRadius < .379 || s.models[0].MotionRadius > .381 {
				t.Fatal("missing wind or skin margin", s.models[0])
			}
			seen := map[uint64]bool{}
			for _, in := range p.Instances {
				if in.MotionID == 0 || seen[in.MotionID] || in.Palette == 0 {
					t.Fatal("missing or duplicate page identity", in)
				}
				seen[in.MotionID] = true
			}
			if err = r.PrewarmFrame(p); err != nil {
				t.Fatal(err)
			}
			if frame < 3 || st.Pending != 0 || st.FeedbackPending || r.Settled(0).Incomplete {
				time.Sleep(time.Millisecond)
				continue
			}
			if (st.Drawn > h.Roots*len(placements)) != wantDetail {
				t.Fatal("detail selection", st, s.pixels)
			}
			if !wantDetail {
				return
			}
			pixels := make([]byte, size*size*4)
			if err = r.ReadView(0, pixels); err != nil {
				t.Fatal(err)
			}
			red, green, upper := pixels[4*(size*32+16)], pixels[4*(size*32+48)+1], pixels[4*(size*16+48)+1]
			t.Logf("pose %.1f, %d drawn, %d resident, centers %d/%d, upper %d", delta, st.Drawn, st.Resident, red, green, upper)
			if red < 175 || green < 175 || (upper > 150) != (delta == 1) {
				t.Fatal("skinned coverage mismatch")
			}
			return
		}
		t.Fatal("page requests did not settle", st, r.Settled(0))
	}
	away := template[0]
	away.Transform[12] = 40
	check(0, []gfx.Instance{away}, false)
	check(0, template, true)
	check(1, template, true)
	check(0, []gfx.Instance{away}, false)
}

func TestArchiveAnimatedParts(t *testing.T) {
	m := skinnedGrid()
	half := uint32(len(m.Indices) / 2)
	m.Submeshes = []gfx.IndexRange{{Count: half}, {First: half, Count: half}}
	m.Morphs = []gfx.MorphTarget{{}, {Vertices: []uint32{0, uint32(len(m.Skin) - 1)}, Position: [][3]float32{{1, 2, 3}, {4, 5, 6}}, Normal: [][3]float32{{0, 1, 0}, {0, 0, 1}}, Tangent: [][3]float32{{0, 0, 1}, {1, 0, 0}}}}
	var dst bytes.Buffer
	if err := Bake(&dst, m, 32768); err != nil {
		t.Fatal(err)
	}
	a, err := OpenArchive(bytes.NewReader(dst.Bytes()), int64(dst.Len()), []gfx.MaterialID{10, 12})
	if err != nil {
		t.Fatal(err)
	}
	seen := map[gfx.MaterialID]bool{}
	for i, p := range a.Pages {
		mesh, err := a.Load(i)
		if err != nil {
			t.Fatal(err)
		}
		if len(mesh.Skin) == 0 || len(mesh.Morphs) != 2 || len(mesh.Morphs[0].Vertices) != 0 {
			t.Fatal("lost pose data", i)
		}
		morph := mesh.Morphs[1]
		for j, index := range morph.Vertices {
			k := 0
			if p.Material == 12 {
				k = 1
			}
			v := mesh.Vertices[int(index)*mesh.Format.Floats():]
			orig := m.Vertices[int(m.Morphs[1].Vertices[k])*m.Format.Floats():]
			if v[6] != orig[6] || v[7] != orig[7] || morph.Position[j] != m.Morphs[1].Position[k] || morph.Normal[j] != m.Morphs[1].Normal[k] || morph.Tangent[j] != m.Morphs[1].Tangent[k] {
				t.Fatal("changed delta or vertex", i, index)
			}
			seen[p.Material] = true
		}
	}
	if len(seen) != 2 {
		t.Fatal("missing animated part", seen)
	}
}
