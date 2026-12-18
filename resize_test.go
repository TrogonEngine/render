package render

import (
	"math"
	"testing"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

// TestResizeStormBoundsDeferredMemory: an offscreen view that keeps
// growing (a dock splitter being dragged) replaces all its render targets
// each time it crosses into a larger size bucket, and with the GPU a few
// frames behind the old ones pile up in deferred deletion. Past Config.DeferredBytes a frame waits for the GPU
// to free the oldest first, so the pile stays bounded by memory, not only
// by frames (§15.11).
func TestResizeStormBoundsDeferredMemory(t *testing.T) {
	storm := func(bound uint64) (peak uint64, st gfx.RenderStats) {
		r, dev := newRenderer(t, null.Config{Lag: 3}, Config{FramesInFlight: 4, DeferredBytes: bound})
		defer closeAll(t, r, dev)
		id, err := r.CreateMesh(cube())
		if err != nil {
			t.Fatal(err)
		}
		p := packet([]gfx.MeshID{id}, 3)
		for i := range 24 {
			p.Views[0].Width, p.Views[0].Height = 640+uint32(i)*8, 360+uint32(i)*4
			if err := r.Render(p); err != nil {
				t.Fatal(err)
			}
			peak = max(peak, r.Stats().DeferredBytes)
		}
		return peak, r.Stats()
	}
	free, st := storm(1 << 62)
	if st.DeferredWaits != 0 {
		t.Fatalf("an unbounded queue waited %d times", st.DeferredWaits)
	}
	if free == 0 {
		t.Fatal("resizing deferred nothing; the test shows nothing")
	}
	bound := free / 3
	peak, st := storm(bound)
	if st.DeferredWaits == 0 {
		t.Fatalf("with a %d-byte bound and up to %d bytes pending, no frame waited", bound, free)
	}
	// After a frame the queue holds at most the bound plus that frame's
	// own targets, which it cannot free before submitting: free/3 is
	// about one frame's worth with the GPU three frames behind.
	if peak > bound+free/2 {
		t.Errorf("with a %d-byte bound the queue held up to %d bytes (unbounded: %d)", bound, peak, free)
	}
	if st.Frames != 24 {
		t.Errorf("%d frames drawn, want 24", st.Frames)
	}
}

// resizer renders one offscreen view at the sizes it is given and counts
// the GPU objects the renderer creates.
type resizer struct {
	t   *testing.T
	r   *Renderer
	dev *null.Device
	p   *gfx.FramePacket
}

func newResizer(t *testing.T, cfg Config) *resizer {
	r, dev := newRenderer(t, null.Config{}, cfg)
	id, err := r.CreateMesh(cube())
	if err != nil {
		t.Fatal(err)
	}
	return &resizer{t, r, dev, packet([]gfx.MeshID{id}, 3)}
}

// draw renders a w by h frame, reads it back at that size, and returns
// how many textures, buffers and bind groups it created.
func (z *resizer) draw(w, h uint32) (textures, buffers, groups uint64) {
	z.t.Helper()
	before := z.dev.Counts().Creates
	z.p.Views[0].Width, z.p.Views[0].Height = w, h
	if err := z.r.Render(z.p); err != nil {
		z.t.Fatal(err)
	}
	if err := z.r.ReadView(0, make([]byte, w*h*4)); err != nil {
		z.t.Fatalf("%dx%d: %v", w, h, err)
	}
	after := z.dev.Counts().Creates
	return after[gfx.KindTexture] - before[gfx.KindTexture], after[gfx.KindBuffer] - before[gfx.KindBuffer],
		after[gfx.KindBindGroup] - before[gfx.KindBindGroup]
}

func (z *resizer) bucket() [2]uint32 { return [2]uint32{z.r.views[0].bw, z.r.views[0].bh} }

// TestResizeStormInsideBucket: render targets are allocated in 64-pixel
// buckets, so a storm of sizes inside one bucket (a dock splitter
// dragged a little) creates no GPU objects, and every pass on the view's
// targets draws only the view's part of them (edge case 129, §15.11).
func TestResizeStormInsideBucket(t *testing.T) {
	z := newResizer(t, Config{})
	defer closeAll(t, z.r, z.dev)
	if tex, _, _ := z.draw(300, 173); tex == 0 {
		t.Fatal("the first frame created no targets")
	}
	if b := z.bucket(); b != [2]uint32{320, 192} {
		t.Fatalf("300x173 has targets of %v, want the 64-pixel bucket 320x192", b)
	}
	for i := range uint32(64) {
		w, h := 257+i, 192-i
		if tex, buf, grp := z.draw(w, h); tex+buf+grp != 0 {
			t.Fatalf("%dx%d, inside the bucket, created %d textures, %d buffers and %d bind groups", w, h, tex, buf, grp)
		}
		checkDrawnArea(t, z, w, h)
	}
	if b := z.bucket(); b != [2]uint32{320, 192} {
		t.Fatalf("the storm moved the targets to %v", b)
	}
}

// checkDrawnArea checks that every render pass of the last frame on one
// of the view's targets draws the view's w by h part of it, and each
// bloom level its own part.
func checkDrawnArea(t *testing.T, z *resizer, w, h uint32) {
	t.Helper()
	v := &z.r.views[0]
	view := map[gfx.TextureID]bool{v.out: true, v.hdr: true, v.depth: true, v.ao: true, v.rtRefl: true}
	level := map[gfx.TextureID][2]uint32{}
	for i := range v.bloomN {
		level[v.bloom[i]] = v.bloomUsed[i]
	}
	if v.bloomUsed[0] != [2]uint32{w / 2, h / 2} {
		t.Fatalf("%dx%d: bloom level 0 drawn at %v", w, h, v.bloomUsed[0])
	}
	l := z.dev.LastSubmit()
	n := 0
	for _, p := range l.Passes {
		target := p.Color.Target
		if target == 0 {
			target = p.Depth.Target
		}
		got := [2]uint32{p.Width, p.Height}
		switch {
		case view[target]:
			if got != [2]uint32{w, h} {
				t.Fatalf("%dx%d: pass %q on %s draws %v", w, h, p.Label, z.dev.Label(target.Resource()), got)
			}
			n++
		case level[target] != [2]uint32{}:
			if got != level[target] {
				t.Fatalf("%dx%d: bloom pass %q draws %v of a level drawn at %v", w, h, p.Label, got, level[target])
			}
			n++
		}
	}
	if n < 4 {
		t.Fatalf("only %d passes on the view's targets", n)
	}
}

// TestResizeCrossingBucket: a view that grows past its bucket
// reallocates its targets once, in that frame, and not again while it
// stays inside the new bucket.
func TestResizeCrossingBucket(t *testing.T) {
	z := newResizer(t, Config{})
	defer closeAll(t, z.r, z.dev)
	z.draw(320, 192)
	textures := uint64(5 + len(z.r.views[0].bloom)) // output, HDR, depth, AO, reflections, bloom levels
	tex, _, _ := z.draw(321, 192)
	if b := z.bucket(); b != [2]uint32{384, 192} {
		t.Fatalf("321x192 has targets of %v, want 384x192", b)
	}
	if tex != textures {
		t.Fatalf("crossing the bucket created %d textures, want the view's %d once", tex, textures)
	}
	for w := uint32(322); w <= 384; w += 7 {
		if tex, buf, grp := z.draw(w, 150); tex+buf+grp != 0 {
			t.Fatalf("%dx150 created %d textures, %d buffers and %d bind groups", w, tex, buf, grp)
		}
	}
}

// TestResizeShrinkDebounced: a view that shrinks keeps its targets while
// they are within one bucket of its own (hysteresis), and shrinks to its
// bucket only once its size has held for shrinkFrames frames (debounce);
// sizes that keep changing never shrink them. Growing is never delayed.
func TestResizeShrinkDebounced(t *testing.T) {
	z := newResizer(t, Config{})
	defer closeAll(t, z.r, z.dev)
	z.draw(640, 384)
	// One bucket smaller in each dimension: kept, however long it holds.
	for range 3 * shrinkFrames {
		if tex, _, _ := z.draw(570, 310); tex != 0 {
			t.Fatal("a view one bucket smaller than its targets reallocated them")
		}
	}
	// Much smaller but still moving (a drag): kept.
	for i := range 3 * shrinkFrames {
		if tex, _, _ := z.draw(200+uint32(i%2), 100); tex != 0 {
			t.Fatalf("frame %d of a drag reallocated the targets", i)
		}
	}
	if b := z.bucket(); b != [2]uint32{640, 384} {
		t.Fatalf("targets %v during the drag, want 640x384 kept", b)
	}
	// Settled: shrinks after shrinkFrames frames at the same size.
	for i := range shrinkFrames + 1 {
		tex, _, _ := z.draw(200, 100)
		if i < shrinkFrames && tex != 0 {
			t.Fatalf("shrank %d frames after the size settled, want %d", i, shrinkFrames)
		}
		if i == shrinkFrames && tex == 0 {
			t.Fatalf("did not shrink %d frames after the size settled", i)
		}
	}
	if b := z.bucket(); b != [2]uint32{256, 128} {
		t.Fatalf("settled at 200x100 with targets of %v, want 256x128", b)
	}
	// Growing past the bucket reallocates at once, mid-debounce or not.
	z.draw(250, 120)
	if tex, _, _ := z.draw(700, 130); tex == 0 || z.bucket() != [2]uint32{704, 192} {
		t.Fatalf("growing to 700x130 left the targets at %v", z.bucket())
	}
}

// TestSurfaceResizeBuckets: a window resized inside a bucket creates no
// targets either. The swapchain image is the window's size, so the tone
// mapping draws straight into it; with a pass of the application after
// PassPost (it draws with the view's depth, of the bucket's size) the view
// draws into an output of its own and a last pass copies the view's part
// into the swapchain image. The null device rejects attachments of two
// sizes in one pass, as WebGPU does.
func TestSurfaceResizeBuckets(t *testing.T) {
	r, dev := newRenderer(t, null.Config{SurfaceWidth: 300, SurfaceHeight: 173}, Config{})
	defer closeAll(t, r, dev)
	m, _ := r.CreateMesh(cube())
	if err := r.PrewarmBuiltins(gfx.FormatBGRA8Unorm); err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{m}, 3)
	p.Views[0].Target = gfx.TargetSurface
	last := func() gfx.RenderPassDesc {
		l := dev.LastSubmit()
		return l.Passes[len(l.Passes)-1]
	}
	draw := func(w, h uint32) uint64 {
		t.Helper()
		dev.SetSurfaceSize(w, h)
		before := dev.Counts().Creates[gfx.KindTexture]
		if err := r.Render(p); err != nil {
			t.Fatalf("%dx%d: %v", w, h, err)
		}
		if pass := last(); dev.Label(pass.Color.Target.Resource()) != "surface" || pass.Width != w || pass.Height != h {
			t.Fatalf("%dx%d: the last pass draws %dx%d into %q", w, h, pass.Width, pass.Height, dev.Label(pass.Color.Target.Resource()))
		}
		return dev.Counts().Creates[gfx.KindTexture] - before
	}
	draw(300, 173)
	for i := range uint32(40) {
		if n := draw(260+i, 190-i); n != 0 {
			t.Fatalf("a window resized to %dx%d inside its bucket created %d textures", 260+i, 190-i, n)
		}
	}
	if r.views[0].copy != 0 {
		t.Fatal("with only the built-in passes the view drew into a copy")
	}
	var drawn mgl32.Mat4
	var n int
	if err := r.RegisterPass(gfx.PassOverlay, recordPass{&drawn, &n}); err != nil {
		t.Fatal(err)
	}
	draw(300, 173)
	if r.views[0].copy == 0 || last().Label != "surface.copy" || n == 0 {
		t.Fatalf("with an overlay pass: copy %v, last pass %q, overlay drawn %d times", r.views[0].copy, last().Label, n)
	}
	for i := range uint32(40) {
		if n := draw(260+i, 190-i); n != 0 {
			t.Fatalf("a window resized to %dx%d inside its bucket created %d textures", 260+i, 190-i, n)
		}
	}
}

func TestResolutionScaleResize(t *testing.T) {
	for _, scale := range []float32{.5, .75, 1, 2} {
		z := newResizer(t, Config{ResolutionScale: scale, TargetBucket: 16})
		for _, size := range [][2]uint32{{321, 181}, {322, 182}, {319, 177}, {1, 1}, {1280, 720}} {
			w, h := size[0], size[1]
			z.draw(w, h)
			stats := z.r.Stats()
			iw, ih := uint32(math.Ceil(float64(w)*float64(scale))), uint32(math.Ceil(float64(h)*float64(scale)))
			if stats.InternalWidth != iw || stats.InternalHeight != ih || stats.OutputWidth != w || stats.OutputHeight != h || z.bucket()[0] < iw || z.bucket()[1] < ih {
				t.Fatalf("scale %v: %dx%d -> %dx%d in %v", scale, stats.InternalWidth, stats.InternalHeight, stats.OutputWidth, stats.OutputHeight, z.bucket())
			}
		}
		closeAll(t, z.r, z.dev)
	}
}

// A late framebuffer resize may temporarily invalidate a panel. It must
// not produce an oversized GPU viewport, a stale ID read or a texture leak.
func TestPanelResizeAndCollapse(t *testing.T) {
	r, dev := newRenderer(t, null.Config{SurfaceWidth: 640, SurfaceHeight: 480}, Config{})
	defer closeAll(t, r, dev)
	if err := r.PrewarmBuiltins(gfx.FormatBGRA8Unorm); err != nil {
		t.Fatal(err)
	}
	m, err := r.CreateMesh(cube())
	if err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{m}, 3)
	v := &p.Views[0]
	v.Target, v.X, v.Y, v.Width, v.Height = gfx.TargetPanel, 40, 60, 500, 300
	draw := func(skip bool) {
		t.Helper()
		before := r.Stats().SkippedViews
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
		if (r.Stats().SkippedViews != before) != skip {
			t.Fatalf("unexpected skip for %+v", v)
		}
		if skip {
			if _, err := r.ReadIDs(p); err == nil {
				t.Fatal("returned stale IDs")
			}
		}
	}
	draw(false)
	first := r.views[0].copy
	v.X = 140
	draw(false)
	if first == 0 || r.views[0].copy != first || r.views[0].originX != 140 {
		t.Fatal("moving a panel should reuse the same texture")
	}
	dev.SetSurfaceSize(639, 480)
	draw(true)
	if passes := dev.LastSubmit().Passes; len(passes) != 1 || passes[0].Label != "panel.clear" || passes[0].Color.Load != gfx.LoadClear {
		t.Fatal("missing clear on resize", passes)
	}
	v.X = ^uint32(0)
	draw(true)
	v.X = 30
	draw(false)
	v.Width = 0
	draw(true)
	if w, h := r.TargetSize(0); w != 0 || h != 0 || r.views[0].copy != 0 || r.views[0].blitUniform != 0 {
		t.Fatal("collapsed panel kept targets")
	}
	v.Target = gfx.TargetSurface
	draw(false)
	if r.views[0].copy != 0 || r.Stats().OutputWidth != 639 {
		t.Fatal("direct surface retained panel size or copy")
	}
}

type rejectPanelResource struct {
	gfx.SurfaceDevice
	group bool
}

func (d rejectPanelResource) CreateBuffer(desc *gfx.BufferDesc) (gfx.BufferID, error) {
	if !d.group && desc.Label == "view0.surface.origin" {
		return 0, gfx.ErrUnsupported
	}
	return d.SurfaceDevice.CreateBuffer(desc)
}

func (d rejectPanelResource) CreateBindGroup(desc *gfx.BindGroupDesc) (gfx.BindGroupID, error) {
	if d.group && desc.Label == "view0.surface.copy" {
		return 0, gfx.ErrUnsupported
	}
	return d.SurfaceDevice.CreateBindGroup(desc)
}

func TestPanelResourceRetry(t *testing.T) {
	r, dev := newRenderer(t, null.Config{SurfaceWidth: 400, SurfaceHeight: 300}, Config{})
	defer closeAll(t, r, dev)
	if err := r.PrewarmBuiltins(gfx.FormatBGRA8Unorm); err != nil {
		t.Fatal(err)
	}
	p := &gfx.FramePacket{Views: []gfx.View{{Target: gfx.TargetPanel, Width: 400, Height: 300, View: mgl32.Ident4(), Proj: gfx.PerspectiveReverseZ(1, 4.0/3, .1)}}}
	for _, group := range []bool{false, true} {
		r.dev = rejectPanelResource{dev, group}
		if err := r.Render(p); err == nil {
			t.Fatal("expected allocation failure")
		}
		if slot := &r.views[0]; slot.copy != 0 || slot.blitUniform != 0 || slot.blitGroup != 0 {
			t.Fatal("partial blit resources survived failed allocation")
		}
	}
	r.dev = dev
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
}
