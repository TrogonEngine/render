package render

import (
	"bytes"
	"errors"
	"math"
	"os"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

func streamEffect(calls *int) Deformation {
	return Deformation{MaxDisplacement: 2,
		Vertex: func(i uint32, p, n mgl32.Vec3, c mgl32.Vec4) (mgl32.Vec3, mgl32.Vec3) {
			*calls++
			p[2] += c[0] + float32(i)*c[1]
			n[0] += c[2]
			return p, n
		},
		WGSL: `
fn deform_vertex(i: u32, p: vec3<f32>, n: vec3<f32>, controls: vec4<f32>) -> DeformedVertex {
    let shift = controls.x + f32(i) * controls.y;
    return DeformedVertex(p + vec3<f32>(0.0,0.0,shift),n + vec3<f32>(controls.z,0.0,0.0));
}
`}
}

func TestDeformationStream(t *testing.T) {
	for _, gpu := range []bool{false, true} {
		r, dev := newRenderer(t, null.Config{}, Config{RetainGISources: true})
		calls := 0
		device := &playbackDevice{Device: dev}
		if gpu {
			r.dev = device
		}
		src := cube()
		_, half, rad := meshBounds(src)
		d, err := r.NewDeformationStream(src, streamEffect(&calls))
		if err != nil {
			t.Fatal(err)
		}
		clear(src.Vertices)
		clear(src.Indices)
		id := d.Mesh()
		m, _ := r.meshes.Get(meshHandle(id))
		if d.GPU() != gpu || m.radius != rad+2 || m.half != half.Add(mgl32.Vec3{2, 2, 2}) {
			t.Fatal("incorrect stream bounds or backend", m.radius, m.half, d.GPU())
		}
		p := scenePacket(t, r, 512)
		p.Instances[1].Mesh = id
		p.Instances[1].Color = mgl32.Vec4{.8, .1, .4, 1}
		p.Environment.RayTracing = true
		settle(t, r, p)
		scene := NewScene(p)
		for j := range 3 {
			c := mgl32.Vec4{float32(j) * .25, .1, -.1}
			if err = d.Update(uint64(j), c); err != nil {
				t.Fatal(err)
			}
			if err = d.Update(uint64(j), c); err != nil {
				t.Fatal(err)
			}
			if gpu && calls != j*3 {
				t.Fatal("eager CPU mirror", calls)
			}
			stream := r.autoGI.src.Positions[id]
			if stream.Buffer != m.vbuf || stream.IgnoreTint || stream.Revision != uint64(j+1) || r.rt.streams[id].revision != stream.Revision {
				t.Fatal("consumers diverged", stream)
			}
			if drew, err := r.RenderScene(scene); err != nil || !drew {
				t.Fatal(drew, err)
			}
			if j > 0 && r.RayInstancesVisited() != 1 {
				t.Fatal(r.RayInstancesVisited())
			}
			if len(r.rt.poses.tris) != rayTriangleSize || rayPosition(r.rt.poses.tris)[2] != c[0] {
				t.Fatal("rays used stale data", r.rt.poses.tris)
			}
			r.autoGI.hostPositions(p)
			mesh := r.autoGI.src.Meshes[id]
			r.autoGI.hostPositions(p)
			if mesh.Vertices[2] != c[0] || mesh.Vertices[14] != c[0]+c[1] || mesh.Vertices[3] != c[2] || r.autoGI.src.Meshes[id] != mesh || calls != (j+1)*3 || p.Instances[1].Color[0] != .8 {
				t.Fatal("stale/repeated host GI evaluation", calls, mesh.Vertices)
			}
		}
		if err := d.Close(); err != nil {
			t.Fatal(err)
		}
		if d.Close() != nil || d.Update(4, mgl32.Vec4{}) != gfx.ErrClosed || r.rt.streams[id] != nil || r.autoGI.live[id] != nil {
			t.Fatal("stale stream")
		}
		closeAll(t, r, dev)
	}
}

func TestDeformationStreamRetry(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{RetainGISources: true})
	defer closeAll(t, r, dev)
	var calls int
	effect := streamEffect(&calls)
	if _, err := r.NewDeformationStream(cube(), Deformation{}); err == nil {
		t.Fatal("invalid effect accepted")
	}
	for _, gpu := range []bool{false, true} {
		rec := &playbackDevice{Device: dev}
		r.dev = rec
		if gpu {
			effect.WGSL = streamEffect(&calls).WGSL
		} else {
			effect.WGSL = ""
		}
		d, err := r.NewDeformationStream(cube(), effect)
		if err != nil {
			t.Fatal(err)
		}
		if d.Update(1, mgl32.Vec4{float32(math.Inf(1))}) == nil {
			t.Fatal("nonfinite controls")
		}
		if err = d.Update(1, mgl32.Vec4{.5}); err != nil {
			t.Fatal(err)
		}
		first := bytes.Clone(d.live.host())
		rec.fail = true
		if err = d.Update(2, mgl32.Vec4{1.5}); !errors.Is(err, gfx.ErrUnsupported) || d.live.revision != 1 || !bytes.Equal(d.live.host(), first) {
			t.Fatal("failed update published", err)
		}
		if err = d.Update(2, mgl32.Vec4{1.5}); err != nil || d.live.revision != 2 || bytes.Equal(d.live.host(), first) {
			t.Fatal("failed retry", err)
		}
	}
}

type inspectStreamBuffer struct{ gfx.Device }

func (d inspectStreamBuffer) CreateBuffer(desc *gfx.BufferDesc) (gfx.BufferID, error) {
	c := *desc
	if c.Usage&gfx.BufferVertex != 0 {
		c.Usage |= gfx.BufferCopySrc
	}
	return d.Device.CreateBuffer(&c)
}

func TestVulkanDeformationStream(t *testing.T) {
	if testing.Short() || os.Getenv("GOD3_GFX_BACKEND") != "vulkan" {
		t.Skip("requires Vulkan")
	}
	s := newStage(t, 48, 48, Config{DynamicGI: GIConfig{Enabled: true, Rays: 8, ProbeBudget: 1}, NoBackgroundPrewarm: true})
	r, p := s.r, s.p
	dev := r.dev
	r.dev = inspectStreamBuffer{dev}
	var calls int
	d, err := r.NewDeformationStream(cube(), streamEffect(&calls))
	r.dev = dev
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if !d.GPU() {
		t.Fatal("GPU deformation disabled")
	}
	p.Instances = []gfx.Instance{{Mesh: d.Mesh(), Transform: mgl32.Translate3D(0, 0, -2), Color: mgl32.Vec4{1, .7, .6, 1}}}
	m, _ := r.meshes.Get(meshHandle(d.Mesh()))
	got := make([]byte, len(d.rest))
	for i, c := range []mgl32.Vec4{{.25, .5, .125}, {-.5, -.25, .125}, {3, 0, 0}} {
		if err = d.Update(uint64(i), c); err != nil {
			t.Fatal(err)
		}
		p.Frame++
		if err = r.Render(p); err != nil {
			t.Fatal(err)
		}
		if calls != 3*i || r.autoGI.hostDeformation || !r.autoGI.active || r.autoGI.src.Positions[d.id].Buffer != m.vbuf {
			t.Fatal("unexpected host fallback", calls, r.GPUAnimationStats())
		}
		if err = dev.(gfx.BufferReader).ReadBuffer(m.vbuf, 0, got); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, d.live.host()) {
			t.Fatal("GPU and portable vertices differ", i, got, d.live.host())
		}
	}
}

func TestDeformationStreamNativeRays(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{HardwareRayQueries: true, AntiAliasing: AAOff, RetainGISources: true})
	defer closeAll(t, r, dev)
	r.dev = &rayPlaybackDevice{rayCacheTestDevice: &rayCacheTestDevice{Device: &playbackDevice{Device: dev}}, scene: &r.rt}
	var calls int
	d, err := r.NewDeformationStream(cube(), streamEffect(&calls))
	if err != nil {
		t.Fatal(err)
	}
	p := scenePacket(t, r, 256)
	p.Environment.RayTracing = true
	p.Instances[0].Mesh = d.Mesh()
	p.Instances[1].Mesh = d.Mesh()
	settle(t, r, p)
	s := NewScene(p)
	for i := range 3 {
		if err = d.Update(uint64(i), mgl32.Vec4{float32(i) * .1}); err != nil {
			t.Fatal(err)
		}
		if drew, err := r.RenderScene(s); err != nil || !drew {
			t.Fatal(drew, err)
		}
		if !r.rt.native.active || !r.rt.gpu.enabled || calls != 0 {
			t.Fatal("native path used host geometry", calls, r.RayBuildStats())
		}
		if i > 0 && (r.RayBuildStats().Refit != 1 || r.RayInstancesVisited() != 2) {
			t.Fatal("lost shared geometry", r.RayBuildStats(), r.RayInstancesVisited())
		}
	}
}

type rejectStreamStorage struct{ *rayPlaybackDevice }

func (d rejectStreamStorage) CreateBuffer(desc *gfx.BufferDesc) (gfx.BufferID, error) {
	if desc.Usage&gfx.BufferVertex != 0 && desc.Usage&gfx.BufferStorage != 0 {
		return 0, gfx.ErrUnsupported
	}
	return d.Device.CreateBuffer(desc)
}
func TestDeformationStreamStorageFallback(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{HardwareRayQueries: true, RetainGISources: true})
	defer closeAll(t, r, dev)
	r.dev = rejectStreamStorage{&rayPlaybackDevice{rayCacheTestDevice: &rayCacheTestDevice{Device: &playbackDevice{Device: dev}}, scene: &r.rt}}
	var calls int
	d, err := r.NewDeformationStream(cube(), streamEffect(&calls))
	if err != nil {
		t.Fatal(err)
	}
	if d.GPU() || !r.autoGI.hostDeformation {
		t.Fatal("missing host fallback")
	}
	if err = d.Update(1, mgl32.Vec4{.25}); err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{d.Mesh()}, 1)
	p.Environment.RayTracing = true
	settle(t, r, p)
	if err = r.Render(p); err != nil {
		t.Fatal(err)
	}
	if !r.rt.native.active || r.rt.gpu.enabled || calls != 3 {
		t.Fatal("native traversal lost CPU geometry", calls, r.RayBuildStats())
	}
}
