package render_test

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"uuid"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render"
	"github.com/trogonengine/render/null"
	"github.com/trogonengine/render/testscene"
	"github.com/trogonengine/render/wgpu"
)

const outlineW, outlineH = 96, 64

// syncLog is a log the background pipeline builder may write to as well.
type syncLog struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *syncLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *syncLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

type outlineFixture struct {
	t    *testing.T
	r    *render.Renderer
	cube gfx.MeshID
	k    gfx.FramePacket
}

func newOutlineFixture(t *testing.T, cfg render.Config) *outlineFixture {
	t.Helper()
	backend := gfx.Backend(os.Getenv("GOD3_GFX_BACKEND"))
	if backend == "" {
		backend = gfx.BackendSoftware
	}
	dev, err := wgpu.Open(wgpu.Config{Backend: backend})
	if err != nil {
		t.Fatal(err)
	}
	cfg.ShadowSize, cfg.ProbeSize, cfg.TargetBucket = 64, 16, 32
	log := new(syncLog)
	cfg.Logger = slog.New(slog.NewTextHandler(log, nil))
	t.Cleanup(func() {
		if s := log.String(); strings.Contains(s, "compiled inside a frame; prewarm it\" shader=trogon.outline") {
			t.Error("the outline stalls a frame:", s)
		}
	})
	r, err := render.New(dev, cfg)
	if err != nil {
		dev.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := r.Close(); err != nil {
			t.Error(err)
		}
		if err := dev.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	f := &outlineFixture{t: t, r: r}
	if f.cube, err = r.CreateMesh(testscene.CubeMesh()); err != nil {
		t.Fatal(err)
	}
	f.k = gfx.FramePacket{Sun: testscene.Sun(), Views: []gfx.View{{Width: outlineW, Height: outlineH,
		View: mgl32.LookAtV(mgl32.Vec3{0, 0, 5}, mgl32.Vec3{}, mgl32.Vec3{0, 1, 0}),
		Proj: gfx.PerspectiveReverseZ(mgl32.DegToRad(45), float32(outlineW)/outlineH, .1)}}}
	return f
}

// add places a blue cube with edges of length scale and returns its entity.
func (f *outlineFixture) add(at mgl32.Vec3, scale float32) uuid.UUID {
	scale /= 2 // the mesh reaches from -1 to 1
	id := uuid.UUID{15: byte(len(f.k.Instances) + 1)}
	f.k.Instances = append(f.k.Instances, gfx.Instance{Entity: id, Mesh: f.cube, Color: mgl32.Vec4{0, 0, 1, 1},
		Transform: mgl32.Translate3D(at[0], at[1], at[2]).Mul4(mgl32.Scale3D(scale, scale, scale))})
	return id
}

func (f *outlineFixture) set(list ...render.Outline) {
	f.t.Helper()
	if err := f.r.SetOutlines(list); err != nil {
		f.t.Fatal(err)
	}
}

func (f *outlineFixture) draw() *image.NRGBA {
	f.t.Helper()
	for i := 0; ; i++ {
		f.k.Frame++
		f.k.Revision++
		if err := f.r.Render(&f.k); err != nil {
			f.t.Fatal(err)
		}
		if !f.r.Settled(f.k.Revision).Incomplete {
			break
		}
		if i == 20000 {
			f.t.Fatal("the frame never completes")
		}
		time.Sleep(time.Millisecond) // pipelines build in the background
	}
	img := image.NewNRGBA(image.Rect(0, 0, outlineW, outlineH))
	if err := f.r.ReadView(0, img.Pix); err != nil {
		f.t.Fatal(err)
	}
	return img
}

// owners is the packet instance + 1 seen at each pixel.
func (f *outlineFixture) owners() []int {
	f.t.Helper()
	ids, err := f.r.ReadIDs(&f.k)
	if err != nil {
		f.t.Fatal(err)
	}
	out := make([]int, outlineW*outlineH)
	for i := range out {
		p := ids.Pixels[i*4:]
		out[i] = int(p[0]) | int(p[1])<<8 | int(p[2])<<16
	}
	return out
}

func line(width, hidden float32, ids ...uuid.UUID) render.Outline {
	return render.Outline{Entities: ids, Color: mgl32.Vec4{1, 0, 0, 1}, Width: width, Hidden: hidden}
}

func isRed(img *image.NRGBA, x, y int) bool {
	c := img.NRGBAAt(x, y)
	return c.R > 240 && c.G < 10 && c.B < 10
}

// TestOutlineRing compares every pixel with its distance to the object.
func TestOutlineRing(t *testing.T) {
	for name, cfg := range map[string]render.Config{"plain": {}, "scaled": {ResolutionScale: .5}, "msaa": {AntiAliasing: render.AAMSAA4x}} {
		t.Run(name, func(t *testing.T) {
			if name == "msaa" && os.Getenv("GOD3_GFX_BACKEND") == "" {
				t.Skip("software has no multisampled depth")
			}
			f := newOutlineFixture(t, cfg)
			a := f.add(mgl32.Vec3{}, 1)
			clean := f.draw()
			own := f.owners()
			f.set(line(3, 0, a))
			img := f.draw()
			saveOutline(t, "ring-"+name, img)
			ring := 0
			for y := range outlineH {
				for x := range outlineW {
					near := math.Inf(1)
					for dy := -5; dy <= 5; dy++ {
						for dx := -5; dx <= 5; dx++ {
							qx, qy := x+dx, y+dy
							if qx >= 0 && qy >= 0 && qx < outlineW && qy < outlineH && own[qy*outlineW+qx] == 1 {
								near = min(near, math.Hypot(float64(dx), float64(dy)))
							}
						}
					}
					switch {
					case near == 0 || near >= 4:
						if img.NRGBAAt(x, y) != clean.NRGBAAt(x, y) {
							t.Fatalf("pixel %d,%d at distance %g changed", x, y, near)
						}
					case near <= 3:
						ring++
						if !isRed(img, x, y) {
							t.Fatalf("pixel %d,%d at distance %g is %v", x, y, near, img.NRGBAAt(x, y))
						}
					}
				}
			}
			if ring < 100 {
				t.Fatalf("only %d outline pixels", ring)
			}
			f.set()
			if got := f.draw(); !bytes.Equal(got.Pix, clean.Pix) {
				t.Error("the outline remains after it was removed")
			}
		})
	}
}

// count returns the red pixels in columns [x0, x1).
func count(img *image.NRGBA, x0, x1 int) (n int) {
	for y := range outlineH {
		for x := x0; x < x1; x++ {
			if isRed(img, x, y) {
				n++
			}
		}
	}
	return n
}

// Two touching cubes share a silhouette in one outline, and have a line
// between them in two.
func TestOutlineGroups(t *testing.T) {
	f := newOutlineFixture(t, render.Config{})
	a, b := f.add(mgl32.Vec3{-.5, 0, 0}, 1), f.add(mgl32.Vec3{.5, 0, .4}, 1)
	f.set(line(2, 0, a, b))
	img := f.draw()
	saveOutline(t, "group", img)
	middle := func(img *image.NRGBA) (n int) {
		for x := outlineW/2 - 6; x < outlineW/2+6; x++ {
			if isRed(img, x, outlineH/2) {
				n++
			}
		}
		return n
	}
	if n := middle(img); n != 0 {
		t.Errorf("%d line pixels inside a group", n)
	}
	f.set(line(2, 0, a), line(2, 0, b))
	img = f.draw()
	saveOutline(t, "pair", img)
	if n := middle(img); n < 2 || n > 3 {
		t.Errorf("%d line pixels between two outlined objects, want 2", n)
	}
	own := f.owners()
	for i, o := range own {
		if o == 2 && isRed(img, i%outlineW, i/outlineW) {
			t.Fatal("the farther object's line covers the nearer object")
		}
	}
}

func TestOutlineHidden(t *testing.T) {
	f := newOutlineFixture(t, render.Config{})
	a := f.add(mgl32.Vec3{}, 1)
	f.add(mgl32.Vec3{.75, 0, 1.5}, 1.3) // covers the right half
	f.set(line(2, 0, a))
	img := f.draw()
	saveOutline(t, "hidden", img)
	own, edge := f.owners(), 0
	for own[outlineH/2*outlineW+edge] != 2 {
		edge++
	}
	// The cover's own edge may show one scene texel of the line.
	left, right := count(img, 0, edge), count(img, edge+2, outlineW)
	if left < 40 || right != 0 {
		t.Errorf("%d line pixels in the open and %d behind the cover", left, right)
	}
	f.set(line(2, 1, a))
	img = f.draw()
	saveOutline(t, "xray", img)
	if n := count(img, edge+2, outlineW); n < 40 {
		t.Errorf("%d line pixels through the cover", n)
	}
}

// Outlined objects outside the view or in the middle of a crowd.
func TestOutlinePlacement(t *testing.T) {
	f := newOutlineFixture(t, render.Config{})
	for i := range 12 {
		f.add(mgl32.Vec3{float32(i%4)*.9 - 1.35, float32(i/4)*.9 - .9, 0}, .4)
	}
	away := f.add(mgl32.Vec3{0, 0, 40}, 1)
	clean := f.draw()
	f.set(line(2, 1, away))
	if got := f.draw(); !bytes.Equal(got.Pix, clean.Pix) {
		t.Error("an object behind the camera has a line")
	}
	f.set(line(1, 1, f.k.Instances[2].Entity, f.k.Instances[9].Entity))
	img := f.draw()
	saveOutline(t, "crowd", img)
	own := f.owners()
	touched := map[int]bool{}
	for i := range own {
		x, y := i%outlineW, i/outlineW
		if !isRed(img, x, y) {
			continue
		}
		for _, d := range [][2]int{{1, 0}, {-1, 0}, {0, 1}, {0, -1}} {
			if qx, qy := x+d[0], y+d[1]; qx >= 0 && qy >= 0 && qx < outlineW && qy < outlineH && own[qy*outlineW+qx] != 0 {
				touched[own[qy*outlineW+qx]] = true
			}
		}
	}
	if len(touched) != 2 || !touched[3] || !touched[10] {
		t.Errorf("lines around instances %v, want 3 and 10", touched)
	}
}

// The temporal history must not smear or shake the line.
func TestOutlineTemporal(t *testing.T) {
	render.SideBySide(t)
	f := newOutlineFixture(t, render.Config{AntiAliasing: render.AATemporal})
	f.set(line(2, 0, f.add(mgl32.Vec3{}, 1)))
	want := 0
	for i := range 6 {
		n := count(f.draw(), 0, outlineW)
		if i == 0 {
			want = n
		}
		if n != want || n < 60 {
			t.Fatalf("frame %d has %d line pixels, the first %d", i, n, want)
		}
	}
}

// BenchmarkOutline times whole 1920x1080 frames with a large object.
func BenchmarkOutline(b *testing.B) {
	if os.Getenv("GOD3_GFX_BACKEND") == "" {
		b.Skip("needs GOD3_GFX_BACKEND")
	}
	dev, err := wgpu.Open(wgpu.Config{Backend: gfx.Backend(os.Getenv("GOD3_GFX_BACKEND"))})
	if err != nil {
		b.Fatal(err)
	}
	defer dev.Close()
	r, err := render.New(dev, render.Config{Logger: slog.New(slog.NewTextHandler(new(bytes.Buffer), nil))})
	if err != nil {
		b.Fatal(err)
	}
	defer r.Close()
	mesh, err := r.CreateMesh(testscene.CubeMesh())
	if err != nil {
		b.Fatal(err)
	}
	id := uuid.UUID{1}
	k := &gfx.FramePacket{Sun: testscene.Sun(), Views: []gfx.View{{Width: 1920, Height: 1080, View: mgl32.Translate3D(0, 0, -4),
		Proj: gfx.PerspectiveReverseZ(.9, 16./9, .1)}}, Instances: []gfx.Instance{{Entity: id, Mesh: mesh, Transform: mgl32.Ident4()}}}
	for _, width := range []float32{0, 1, 2, 4, 8} {
		b.Run(fmt.Sprintf("width%g", width), func(b *testing.B) {
			var list []render.Outline
			if width > 0 {
				list = append(list, line(width, .3, id))
			}
			if err := r.SetOutlines(list); err != nil {
				b.Fatal(err)
			}
			for range 5 {
				if err := r.Render(k); err != nil {
					b.Fatal(err)
				}
			}
			for b.Loop() {
				if err := r.Render(k); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func TestOutlineLifetime(t *testing.T) {
	dev := null.New(null.Config{})
	r, err := render.New(dev, render.Config{NoBackgroundPrewarm: true, TargetBucket: 32})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	mesh, err := r.CreateMesh(testscene.CubeMesh())
	if err != nil {
		t.Fatal(err)
	}
	id := uuid.UUID{1}
	v := gfx.View{Width: 64, Height: 32, View: mgl32.Translate3D(0, 0, -5), Proj: gfx.PerspectiveReverseZ(1, 2, .1)}
	k := &gfx.FramePacket{Views: []gfx.View{v, v}, Instances: []gfx.Instance{{Entity: id, Mesh: mesh, Transform: mgl32.Ident4()}}}
	draw := func() bool {
		t.Helper()
		k.Frame++
		ok, err := r.RenderIfChanged(k, 1)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	rest := func() {
		t.Helper()
		for range 200 {
			if !draw() {
				return
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatal("the static view keeps drawing")
	}
	rest()
	base := dev.Counts()
	list := []render.Outline{line(2, 0, id)}
	for i, set := range [][]render.Outline{list, nil, list} {
		if err := r.SetOutlines(set); err != nil {
			t.Fatal(err)
		}
		if !draw() {
			t.Errorf("change %d did not redraw", i)
		}
		rest()
	}
	if err := r.SetOutlines(list); err != nil {
		t.Fatal(err)
	}
	if draw() {
		t.Error("an unchanged selection redrew the view")
	}
	before := dev.Counts().Creates
	for range 5 {
		if err := r.Render(k); err != nil {
			t.Fatal(err)
		}
	}
	if after := dev.Counts().Creates; after != before || before == base.Creates {
		t.Errorf("steady frames create objects: %v, then %v", before, after)
	}
	k.Views[0].Width, k.Views[1].Width = 300, 20
	draw()
	bad := []render.Outline{
		{Entities: []uuid.UUID{id}, Color: mgl32.Vec4{1, 1, 1, 1}},
		{Entities: []uuid.UUID{id}, Color: mgl32.Vec4{1, 1, 1, 1}, Width: render.MaxOutlineWidth + 1},
		{Entities: []uuid.UUID{id}, Color: mgl32.Vec4{1, 1, 1, 2}, Width: 1},
		{Entities: []uuid.UUID{id}, Color: mgl32.Vec4{float32(math.NaN()), 1, 1, 1}, Width: 1},
		{Entities: []uuid.UUID{{}}, Color: mgl32.Vec4{1, 1, 1, 1}, Width: 1},
		{Entities: []uuid.UUID{id}, Color: mgl32.Vec4{1, 1, 1, 1}, Width: 1, Hidden: 2},
	}
	for i := range bad {
		if r.SetOutlines(bad[i:i+1]) == nil {
			t.Errorf("outline %d was accepted", i)
		}
	}
	if err := r.Close(); err != nil {
		t.Error(err)
	}
	if err := dev.Close(); err != nil {
		t.Error(err) // fails on leaked handles
	}
}

// saveOutline writes img when TROGON_OUTLINE_OUT names a directory.
func saveOutline(t *testing.T, name string, img *image.NRGBA) {
	dir := os.Getenv("TROGON_OUTLINE_OUT")
	if dir == "" {
		return
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name+".png"), b.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}
