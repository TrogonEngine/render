package render

import (
	"errors"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

func pagedSpotScene(t *testing.T, r *Renderer, count int) *gfx.FramePacket {
	t.Helper()
	p := shadowScene(t, r, 1)
	p.Sun.Shadows = false
	p.Instances[0].Transform = mgl32.Translate3D(-.5, -.5, -4)
	l := p.Lights[0]
	l.Direction = mgl32.Vec3{0, 0, -1}
	p.Lights = nil
	for i := range count {
		l.Position = mgl32.Vec3{0, 0, float32(i) * .01}
		p.Lights = append(p.Lights, l)
	}
	return p
}

func TestVirtualShadowPressure(t *testing.T) {
	r, d := newRenderer(t, null.Config{Lag: 2}, Config{VirtualShadows: true, ShadowSize: 128})
	defer closeAll(t, r, d)
	p := pagedSpotScene(t, r, 49)
	check := func(n, fine, coarse, overflow int) {
		t.Helper()
		p.Lights = p.Lights[:n]
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
		stats := r.VirtualShadowStats()
		if stats.FineFaces != fine || stats.CoarseFaces != coarse || stats.Pages != 4*fine+coarse || stats.OverflowLights != overflow {
			t.Fatalf("%d lights: %+v", n, stats)
		}
		if l := r.Stats().Lights; l.Shadowed != n-overflow || l.ShadowOverflow != overflow {
			t.Fatal(l)
		}
		var used uint64
		for i, f := range r.virtual.table.Faces[:r.virtual.faces] {
			ids := f.Pages[:]
			if i >= fine {
				if f.Pages != [4]uint32{ids[0], ids[0], ids[0], ids[0]} {
					t.Fatalf("partial coarse face %d: %v", i, ids)
				}
				ids = ids[:1]
			}
			for _, id := range ids {
				if id == 0 || id > maxShadowPages || used&(1<<id) != 0 {
					t.Fatalf("invalid or repeated page %d at face %d", id, i)
				}
				used |= 1 << id
			}
		}
		var cleared, preserved uint32
		for _, pass := range d.LastSubmit().Passes {
			if pass.Depth.Target != r.shared.shadowMap {
				continue
			}
			layer := int(pass.Depth.Layer) - r.cfg.Cascades
			if layer < 0 || layer >= MaxShadowSlots || used&(15<<(4*layer+1)) == 0 {
				t.Fatal("draw to unmapped layer")
			}
			bit := uint32(1) << layer
			if pass.Depth.Load == gfx.LoadClear {
				if (cleared|preserved)&bit != 0 {
					t.Fatal("late layer clear would erase a neighboring page")
				}
				cleared |= bit
			} else if cleared&bit == 0 {
				preserved |= bit
			}
		}
	}
	check(49, 0, 48, 1)
	check(48, 0, 48, 0)
	if s := r.ShadowCacheStats(); s.Reused != 48 || s.Rendered != 0 {
		t.Fatal(s)
	}
	check(13, 11, 2, 0)
	check(12, 12, 0, 0)
	check(12, 12, 0, 0)
	if s := r.ShadowCacheStats(); s.Reused != 48 || s.Rendered != 0 {
		t.Fatal(s)
	}
	// Reverse selection order without changing any projection.
	for i := range p.Lights {
		p.Lights[i].Intensity = float32(i + 1)
	}
	check(12, 12, 0, 0)
	if s := r.ShadowCacheStats(); s.Reused != 48 || s.Rendered != 0 {
		t.Fatal(s)
	}
	p.Lights[5].Position[2] += .75
	check(12, 12, 0, 0)
	if s := r.ShadowCacheStats(); s.Reused != 44 || s.Rendered != 4 {
		t.Fatal(s)
	}
	check(0, 0, 0, 0)
	if r.frame.Cluster[3] != 0 {
		t.Fatal("stale page table active")
	}
}

func TestVirtualShadowRetryAndViews(t *testing.T) {
	d := &iblDevice{Device: null.New(null.Config{})}
	r, err := New(d, Config{VirtualShadows: true, ShadowSize: 128, Cascades: 2, NoBackgroundPrewarm: true})
	if err != nil {
		t.Fatal(err)
	}
	defer closeAll(t, r, d.Device)
	p := pagedSpotScene(t, r, 2)
	p.Sun.Shadows = true
	p.Views = append(p.Views, p.Views[0])
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	if s := r.ShadowCacheStats(); s.Rendered != 10 || s.Reused != 10 {
		t.Fatal(s)
	}
	if r.views[0].lb.shadowTable == r.views[1].lb.shadowTable {
		t.Fatal("views share mutable mappings")
	}
	if r.shadowLayers() != uint32(2+MaxShadowSlots) {
		t.Fatal("sun must retain independent cascades")
	}
	d.failSubmit = true
	p.Lights[0].Position[2]++
	if err := r.Render(p); !errors.Is(err, errIBL) {
		t.Fatal(err)
	}
	d.failSubmit = false
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	if s := r.ShadowCacheStats(); s.Rendered != 10 || s.Reused != 10 {
		t.Fatalf("reused unsubmitted pages: %+v", s)
	}
	if stats := r.VirtualShadowStats(); stats.Pages != 16 {
		t.Fatal(stats)
	}
}

func TestVirtualShadowSparsePage(t *testing.T) {
	r, d := newRenderer(t, null.Config{}, Config{VirtualShadows: true, ShadowSize: 128})
	defer closeAll(t, r, d)
	p := pagedSpotScene(t, r, 1)
	p.Instances[0].Transform = mgl32.Translate3D(1, 1, -4).Mul4(mgl32.Scale3D(.05, .05, .05))
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	if s := r.VirtualShadowStats(); s.Pages != 1 || s.FineFaces != 1 {
		t.Fatal(s)
	}
	old := r.virtual.table.Faces[0].Pages
	p.Instances[0].Transform[12] = -1
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	if old == r.virtual.table.Faces[0].Pages || r.ShadowCacheStats().Rendered != 1 {
		t.Fatal("old tile survived a quadrant change")
	}
	p.Lights[0].Direction = mgl32.Vec3{0, 0, 1}
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	if s := r.VirtualShadowStats(); s.Pages != 0 || s.CulledFaces != 1 {
		t.Fatal(s)
	}
}

func TestVirtualShadowLowGPUCulling(t *testing.T) {
	r, d := newRenderer(t, null.Config{}, Config{VirtualShadows: true, GPUShadowCulling: true, ShadowSize: 129, Cascades: 3})
	defer closeAll(t, r, d)
	if err := r.SetPreset("Low"); err != nil {
		t.Fatal(err)
	}
	p := pagedSpotScene(t, r, 17)
	for len(p.Instances) < gpuCasterMinBatch {
		p.Instances = append(p.Instances, p.Instances[0])
	}
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	if s := r.VirtualShadowStats(); s.Pages != 16 || s.CoarseFaces != 16 || s.OverflowLights != 1 {
		t.Fatal(s)
	}
	if r.frame.Counts[3] != 3 || r.frame.Cluster[3] != 64 {
		t.Fatal("low preset must keep page origin beyond allocated sun cascades")
	}
	if s := r.GPUShadowStats(); s.Layers != 16 {
		t.Fatal(s)
	}
	p.Lights[3].Position[2] += .75
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	if s := r.ShadowCacheStats(); s.Rendered != 1 || s.Reused != 15 || r.GPUShadowStats().Layers != 1 {
		t.Fatalf("one changed coarse page must preserve its three neighbors: %+v", s)
	}
	list := d.LastSubmit()
	inside, clears := false, 0
	for _, cmd := range list.Cmds {
		switch cmd.Op {
		case gfx.OpBeginPass:
			depth := list.Passes[cmd.Index].Depth
			inside = depth.Target == r.shared.shadowMap
			if inside && depth.Load != gfx.LoadKeep {
				t.Fatal("lost cached siblings")
			}
		case gfx.OpEndPass:
			inside = false
		case gfx.OpDraw:
			if inside && cmd.Count == 6 {
				clears++
			}
		}
	}
	if clears != 1 {
		t.Fatalf("expected one page clear, got %d", clears)
	}
}

func TestLocalShadowLayers(t *testing.T) {
	for _, cfg := range []Config{
		{LocalShadowLayers: -1},
		{LocalShadowLayers: MaxShadowSlots + 1},
		{VirtualShadows: true, ShadowSize: 1, LocalShadowLayers: MaxShadowSlots + 1},
		{VirtualShadows: true, LocalShadowLayers: MaxVirtualShadowLayers + 1},
	} {
		d := null.New(null.Config{})
		defer d.Close()
		if _, err := New(d, cfg); err == nil {
			t.Fatalf("accepted %d layers with virtual=%v size=%d", cfg.LocalShadowLayers, cfg.VirtualShadows, cfg.ShadowSize)
		}
	}
	for _, budget := range []int{1, 13, MaxVirtualShadowLayers} {
		r, d := newRenderer(t, null.Config{}, Config{VirtualShadows: true, ShadowSize: 64, LocalShadowLayers: budget, Cascades: 4})
		if got := r.shadowLayers(); got != uint32(4+budget) {
			t.Fatal(budget, got)
		}
		p := pagedSpotScene(t, r, budget*4+1)
		for i := range 2 {
			if err := r.Render(p); err != nil {
				t.Fatal(err)
			}
			s := r.VirtualShadowStats()
			if s.Pages != budget*4 || s.OverflowLights != 1 || s.CoarseFaces != s.Pages {
				t.Fatal(budget, s)
			}
			if i == 1 && r.ShadowCacheStats().Reused != s.Pages {
				t.Fatal("unchanged pages were discarded", budget, r.ShadowCacheStats())
			}
		}
		closeAll(t, r, d)
	}
}

func TestFixedShadowLayerBudget(t *testing.T) {
	for _, budget := range []int{1, 7, MaxShadowSlots} {
		r, d := newRenderer(t, null.Config{}, Config{ShadowSize: 64, LocalShadowLayers: budget})
		p := pagedSpotScene(t, r, budget+1)
		for _, preset := range []string{"Default", "Low", "Default"} {
			if err := r.SetPreset(preset); err != nil {
				t.Fatal(err)
			}
			if err := r.Render(p); err != nil {
				t.Fatal(err)
			}
			want := budget
			if preset == "Low" {
				want = min(want, 4)
			}
			if stats := r.Stats().Lights; int(stats.Shadowed) != want || int(stats.ShadowOverflow) != budget+1-want {
				t.Fatal(preset, budget, stats)
			}
		}
		closeAll(t, r, d)
	}
}
