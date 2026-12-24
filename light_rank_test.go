package render

import (
	"bytes"
	"encoding/binary"
	"math/rand/v2"
	"os"
	"strings"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/wgpu"
)

type rankedReadback struct{ gfx.Device }

func (d rankedReadback) CreateBuffer(desc *gfx.BufferDesc) (gfx.BufferID, error) {
	b := *desc
	if b.Label == "cluster.retained" || strings.HasSuffix(b.Label, ".lights") || strings.HasSuffix(b.Label, ".light_index") {
		b.Usage |= gfx.BufferCopySrc
	}
	return d.Device.CreateBuffer(&b)
}

func checkRankedLights(t *testing.T, backend gfx.Backend) {
	dev, err := wgpu.Open(wgpu.Config{Backend: backend, NoFallback: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := dev.Close(); err != nil {
			t.Error(err)
		}
	}()
	checkComputeBackend(t, dev.Caps())
	const budget = 65
	r, err := New(rankedReadback{dev}, Config{GPUClusters: true, LocalLights: budget, ShadowSize: 64, ProbeSize: 16, NoBackgroundPrewarm: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := r.Close(); err != nil {
			t.Error(err)
		}
	}()
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	p := clusterPacketForBudget(1733)
	for i := range p.Lights {
		l := &p.Lights[i]
		l.Position = mgl32.Vec3{0, 0, -3}
		l.Color = mgl32.Vec3{1, float32(i) / 2048, .25}
		l.Intensity = 1
	}
	p.Lights[0].Intensity = 0
	p.Lights[1].Position[2] = 10
	p.Lights[2].Type = gfx.LightRect
	p.Lights[2].Width, p.Lights[2].Height = 2, 1
	p.Lights[3].Type, p.Lights[3].Channels = gfx.LightTube, 5
	p.Lights[3].Width, p.Lights[3].Height = 2, .1
	check := func(first, last int, ranked bool) {
		t.Helper()
		p.Frame++
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
		g := r.GPUClusterStats()
		if (g.Ranked > 0) != ranked {
			t.Fatalf("dispatch %d: %+v", p.Frame, g)
		}
		lb := &r.views[0].lb
		if ranked {
			var args [12]byte
			if err := dev.ReadBuffer(lb.gpu.rank.history, rankCapacity*4, args[:]); err != nil {
				t.Fatal(err)
			}
			groups := binary.LittleEndian.Uint32(args[:])
			if (p.Frame == 3 && groups != 0) || (p.Frame != 3 && groups != lb.clusterGroups()) {
				t.Fatalf("unexpected indirect work on frame %d: %d", p.Frame, groups)
			}
		}
		actual := make([]byte, budget*gpuLightSize)
		if err := dev.ReadBuffer(lb.lights, 0, actual); err != nil {
			t.Fatal(err)
		}
		if first < 0 {
			mem := make([]byte, clusterCount*lb.words*4)
			if err := dev.ReadBuffer(lb.indices, 0, mem); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(mem, make([]byte, len(mem))) || r.frame.Counts[0] != 0 {
				t.Fatal("stale unlit cells")
			}
			return
		}
		if p.Frame == 1 {
			mem := make([]byte, clusterCount*lb.words*4)
			if err := dev.ReadBuffer(lb.indices, 0, mem); err != nil {
				t.Fatal(err)
			}
			if bytes.Equal(mem, make([]byte, len(mem))) {
				t.Fatal("no cluster work")
			}
			for k := range budget {
				l := &p.Lights[k+2]
				v := lightVolume(l, lb.view)
				q := lightSpan(l, lb.view, lb.proj, projNear(lb.proj))
				for i := range clusterCount {
					x, y, z := int32(i%clusterTilesX), int32(i/clusterTilesX%clusterTilesY), int32(i/(clusterTilesX*clusterTilesY))
					want := x >= q.x0 && x <= q.x1 && y >= q.y0 && y <= q.y1 && z >= q.z0 && z <= q.z1 && scalarClusterHit(v, &lb.bounds[i])
					bits := binary.LittleEndian.Uint32(mem[4*(i*lb.words+k/32):])
					if want != (bits&(1<<(k%32)) != 0) {
						t.Fatalf("ranked slot %d, cluster %d", k, i)
					}
				}
			}
		}
		for slot, i := range []int{first, last} {
			var want gpuLight
			encodeLight(&want, &p.Lights[i], -1)
			data := make([]byte, gpuLightSize)
			want.Encode(data)
			offset := slot * (budget - 1) * gpuLightSize
			if !bytes.Equal(data, actual[offset:offset+gpuLightSize]) {
				t.Fatalf("frame %d wrong selected index %d in slot %d: %x want %x", p.Frame, i, slot*(budget-1), actual[offset:offset+gpuLightSize], data)
			}
		}
	}
	check(2, 66, true)
	if r.stats.Lights.Overflow != 1733-2-budget || len(r.lightSel.order) > 0 {
		t.Fatal("incorrect overflow or host sort", r.stats.Lights, len(r.lightSel.order))
	}
	check(2, 66, false)
	if r.GPUClusterStats().Reused != 1 {
		t.Fatal("stable list reranked")
	}
	p.Lights[101].Intensity = 1.1
	check(2, 66, true)
	p.Lights[101].Intensity = 1.3
	check(101, 65, true)
	p.Views[0].View = mgl32.Translate3D(0, 0, 15)
	check(-1, -1, true)
	p.Views[0].View = mgl32.Ident4()
	check(101, 65, true)
	p.Lights = p.Lights[:100]
	check(2, 66, false)
	p.Lights = p.Lights[:1733]
	check(101, 65, true)
}

// Keep GPU cluster binning enabled for both measurements. Limiting the
// available workgroup storage selects the ordinary host priority ordering.
func BenchmarkVulkanRanking(b *testing.B) {
	if os.Getenv("GOD3_GFX_BACKEND") != "vulkan" {
		b.Skip("requires Vulkan")
	}
	dev, err := wgpu.Open(wgpu.Config{Backend: gfx.BackendVulkan, NoFallback: true})
	if err != nil {
		b.Fatal(err)
	}
	defer dev.Close()
	for _, kind := range []string{"travel", "static", "edit"} {
		for _, path := range []string{"host", "compute"} {
			b.Run(kind+"/"+path, func(b *testing.B) {
				r, err := New(dev, Config{LocalLights: 256, GPUClusters: true, ShadowSize: 64, ProbeSize: 16, NoBackgroundPrewarm: true})
				if err != nil {
					b.Fatal(err)
				}
				defer r.Close()
				if path == "host" {
					r.limits.MaxComputeWorkgroupStorageSize = 8192
				}
				if err := r.PrewarmBuiltins(); err != nil {
					b.Fatal(err)
				}
				p := clusterPacketForBudget(2048)
				for i := range p.Lights {
					p.Lights[i].Intensity = 1 + float32((i*1009)%2048)/2048
				}
				draw := func() {
					p.Frame++
					if kind == "travel" {
						p.Views[0].View = mgl32.Translate3D(float32(p.Frame%100)*.01, 0, 0)
					}
					if kind == "edit" {
						p.Lights[p.Frame%2048].Intensity += .01
					}
					if err := r.Render(p); err != nil {
						b.Fatal(err)
					}
				}
				for range 20 {
					draw()
				}
				if err := dev.Wait(r.last); err != nil {
					b.Fatal(err)
				}
				if r.views[0].lb.gpu.rank.active != (path == "compute") {
					b.Fatal("wrong ordering path")
				}
				b.ResetTimer()
				for range b.N {
					draw()
				}
				if err := dev.Wait(r.last); err != nil {
					b.Fatal(err)
				}
				b.StopTimer()
			})
		}
	}
}

func TestRankSpanParity(t *testing.T) {
	rng := rand.New(rand.NewPCG(28, 617))
	for i := range 20000 {
		proj := gfx.PerspectiveReverseZ(.5+rng.Float32(), .5+2*rng.Float32(), .1)
		proj[8], proj[9] = rng.Float32()-.5, rng.Float32()-.5
		view := mgl32.HomogRotate3DY(rng.Float32())
		l := gfx.Light{Position: mgl32.Vec3{rng.Float32()*50 - 25, rng.Float32()*50 - 25, 10 - rng.Float32()*100}, Range: .1 + rng.Float32()*8}
		if expected, actual := lightSpan(&l, view, proj, .1), rankSpan(&l, view, proj, .1); expected != actual {
			t.Fatalf("case %d: want %+v got %+v", i, expected, actual)
		}
	}
}
