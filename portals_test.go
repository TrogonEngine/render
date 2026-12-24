package render

import (
	"math"
	"os"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/testscene"
)

// viewStage is a box-built set in even light, seen by a camera at eye height.
type viewStage struct {
	r    *Renderer
	p    *gfx.FramePacket
	cube gfx.MeshID
}

func newViewStage(t *testing.T) *viewStage {
	t.Helper()
	r := areaShadowRenderer(t, false)
	id, err := r.CreateMesh(testscene.CubeMesh())
	if err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{id}, 0)
	p.Sun = gfx.DirectionalLight{Direction: mgl32.Vec3{0, 1, 0}, Color: mgl32.Vec3{1, 1, 1}, Ambient: .5}
	p.Environment = gfx.Environment{NoBloom: true, NoAO: true, NoContactShadows: true}
	v := &p.Views[0]
	v.Width, v.Height = 128, 96
	v.Proj = gfx.PerspectiveReverseZ(.9, 4./3, .05)
	v.View = mgl32.LookAtV(mgl32.Vec3{1.2, 1.6, 4}, mgl32.Vec3{0, 1, 0}, mgl32.Vec3{0, 1, 0})
	return &viewStage{r, p, id}
}

func (s *viewStage) box(color, at, half mgl32.Vec3) {
	s.p.Instances = append(s.p.Instances, gfx.Instance{Mesh: s.cube, Color: color.Vec4(1),
		Transform: mgl32.Translate3D(at[0], at[1], at[2]).Mul4(mgl32.Scale3D(half[0], half[1], half[2]))})
}

// toys are boxes with no symmetry that hides a wrong flip.
func (s *viewStage) toys() []gfx.Instance {
	first := len(s.p.Instances)
	s.box(mgl32.Vec3{.4, .4, .4}, mgl32.Vec3{0, -.1, 2.6}, mgl32.Vec3{3, .1, 2.5})
	s.box(mgl32.Vec3{.9, .1, .1}, mgl32.Vec3{-1, .5, 1.2}, mgl32.Vec3{.3, .5, .3})
	s.box(mgl32.Vec3{.1, .8, .1}, mgl32.Vec3{.4, .9, .8}, mgl32.Vec3{.2, .9, .2})
	s.box(mgl32.Vec3{.1, .2, .9}, mgl32.Vec3{1.3, .3, 1.6}, mgl32.Vec3{.4, .3, .2})
	return append([]gfx.Instance(nil), s.p.Instances[first:]...)
}

// alike compares the pixels of two pictures whose centre lies in the
// opening. A few may differ: an edge falls on either side of a sample.
func alike(t *testing.T, name string, p *gfx.FramePacket, q *gfx.Portal, got, want func(x, y int) [3]byte) {
	t.Helper()
	v := &p.Views[0]
	corners, _, _, _ := portalCorners(q)
	vp := v.Proj.Mul4(v.View)
	inside := func(x, y float32) bool {
		var last float32
		for i := range 4 {
			var at [2]mgl32.Vec2
			for k := range at {
				c := vp.Mul4x1(corners[(i+k)%4].Vec4(1))
				at[k] = mgl32.Vec2{(c[0]/c[3] + 1) / 2 * float32(v.Width), (1 - c[1]/c[3]) / 2 * float32(v.Height)}
			}
			e, d := at[1].Sub(at[0]), mgl32.Vec2{x, y}.Sub(at[0])
			side := (e[0]*d[1] - e[1]*d[0]) / e.Len()
			if math.Abs(float64(side)) < 1.5 || last*side < 0 {
				return false
			}
			last = side
		}
		return true
	}
	n, off, sum, colours := 0, 0, [3]int{}, map[[3]byte]bool{}
	for y := range int(v.Height) {
		for x := range int(v.Width) {
			if !inside(float32(x)+.5, float32(y)+.5) {
				continue
			}
			n++
			a, b := got(x, y), want(x, y)
			colours[b] = true
			for c := range a {
				sum[c] += int(a[c]) - int(b[c])
			}
			for c := range a {
				if d := int(a[c]) - int(b[c]); d < -6 || d > 6 {
					off++
					break
				}
			}
		}
	}
	t.Logf("%s: %d of %d pixels differ, %d colours, sum %v", name, off, n, len(colours), sum)
	if n < 1000 || len(colours) < 4 {
		t.Fatalf("%s: %d pixels of %d colours prove nothing", name, n, len(colours))
	}
	if off*100 > n {
		t.Errorf("%s: %d of %d pixels differ", name, off, n)
	}
}

// What a mirror shows is what a mirrored copy of the room behind it would.
func TestMirrorShowsTwin(t *testing.T) {
	sideBySide(t)
	for _, mode := range []string{"plain", "fog"} {
		s := newViewStage(t)
		toys := s.toys()
		if mode == "fog" {
			s.p.Environment.Fog = gfx.VolumetricFog{Density: .12, Color: mgl32.Vec3{.4, .3, .2}, Steps: 24}
		}
		q := gfx.Portal{Transform: mgl32.Translate3D(0, 1, 0), Size: mgl32.Vec2{3, 2.4}}
		// Something behind the mirror must not show in it.
		s.box(mgl32.Vec3{1, 1, 0}, mgl32.Vec3{0, 1, -.6}, mgl32.Vec3{1.4, 1.1, .1})
		s.p.Portals = []gfx.Portal{q}
		got := s.draw(t)
		if n := s.r.stats.Portals.Views; n != 1 {
			t.Fatalf("%s: %d views for one mirror", mode, n)
		}
		s.p.Portals, s.p.Instances = nil, s.p.Instances[:len(toys)]
		for _, in := range toys {
			in.Transform = mgl32.Scale3D(1, 1, -1).Mul4(in.Transform)
			s.p.Instances = append(s.p.Instances, in)
		}
		alike(t, mode, s.p, &q, got, s.draw(t))
	}
}

func (s *viewStage) draw(t *testing.T) func(x, y int) [3]byte {
	t.Helper()
	return softwareView(t, s.r, s.p)
}

// What a portal shows is what would be there if the other place stood
// behind the opening.
func TestPortalShowsPlace(t *testing.T) {
	s := newViewStage(t)
	toys := s.toys()
	s.p.Instances = s.p.Instances[:0]
	exit := mgl32.Translate3D(40, 3, -7).Mul4(mgl32.HomogRotate3DY(.7))
	for _, in := range toys {
		in.Transform = exit.Mul4(mgl32.Translate3D(0, -1, 0)).Mul4(in.Transform)
		s.p.Instances = append(s.p.Instances, in)
	}
	q := gfx.Portal{Transform: mgl32.Translate3D(.2, 1, .3).Mul4(mgl32.HomogRotate3DY(.2)), Exit: exit, Size: mgl32.Vec2{3, 2.4}}
	s.p.Portals = []gfx.Portal{q}
	got := s.draw(t)
	move := q.Transform.Mul4(mgl32.HomogRotate3DY(math.Pi)).Mul4(exit.Inv())
	s.p.Portals = nil
	for i := range s.p.Instances {
		s.p.Instances[i].Transform = move.Mul4(s.p.Instances[i].Transform)
	}
	alike(t, "place", s.p, &q, got, s.draw(t))
}

// Two mirrors face to face show each other as often as Depth and the limits
// of a frame allow, and a mirror seen from behind costs nothing.
func TestPortalDepth(t *testing.T) {
	sideBySide(t)
	s := newViewStage(t)
	s.toys()
	front := gfx.Portal{Transform: mgl32.Translate3D(0, 1, 0), Size: mgl32.Vec2{3, 2.4}, Fallback: mgl32.Vec3{4, 0, 4}}
	back := gfx.Portal{Transform: mgl32.Translate3D(0, 1, 5).Mul4(mgl32.HomogRotate3DY(math.Pi)), Size: mgl32.Vec2{3, 2.4}, Fallback: mgl32.Vec3{4, 0, 4}}
	pink := func(at func(x, y int) [3]byte) (n int) {
		for y := range 96 {
			for x := range 128 {
				if c := at(x, y); c[0] > 180 && c[1] < 90 && c[2] > 180 {
					n++
				}
			}
		}
		return n
	}
	last := 1 << 30
	for depth := uint8(1); depth <= 4; depth++ {
		front.Depth, back.Depth = depth, depth
		s.p.Portals = []gfx.Portal{front, back}
		at := s.draw(t)
		if n := s.r.stats.Portals.Views; n != int(depth) {
			t.Errorf("depth %d draws %d views", depth, n)
		}
		if n := pink(at); n >= last || n == 0 {
			t.Errorf("depth %d leaves %d pixels of the fallback, one less %d", depth, n, last)
		} else {
			last = n
		}
	}
	front.Transform = front.Transform.Mul4(mgl32.HomogRotate3DY(math.Pi))
	s.p.Portals = []gfx.Portal{front}
	if s.draw(t); s.r.stats.Portals.Views != 0 || len(s.r.portals.draws) != 0 {
		t.Error("the back of a mirror is drawn")
	}
	front.Transform = mgl32.Translate3D(0, 1, 0)
	front.Range = 1
	s.p.Portals = []gfx.Portal{front}
	if at := s.draw(t); s.r.stats.Portals.Views != 0 || pink(at) == 0 {
		t.Error("a mirror out of range shows a view")
	}
	s.p.Portals = nil
	for i := range gfx.MaxPortalViews + 3 {
		s.p.Portals = append(s.p.Portals, gfx.Portal{Transform: mgl32.Translate3D(-2+.22*float32(i), 1, 0), Size: mgl32.Vec2{.2, .5}})
	}
	s.draw(t)
	if got := s.r.stats.Portals; got.Views != gfx.MaxPortalViews || got.Dropped != 3 {
		t.Errorf("a wall of mirrors gives %+v", got)
	}
}

// Broken portals draw nothing, and without portals nothing is built.
func TestPortalLimits(t *testing.T) {
	s := newViewStage(t)
	s.toys()
	s.draw(t)
	if s.r.portals.registered || s.r.portals.buf != 0 {
		t.Error("a frame without portals sets them up")
	}
	if _, st := s.r.cache.state(portalKey(true)); st != pipeMissing {
		t.Error("a frame without portals builds their pipelines")
	}
	nan := float32(math.NaN())
	good := gfx.Portal{Transform: mgl32.Translate3D(0, 1, 0), Size: mgl32.Vec2{1, 1}}
	bad := make([]gfx.Portal, 5)
	for i := range bad {
		bad[i] = good
	}
	bad[0].Transform = mgl32.Mat4{}
	bad[1].Transform[12] = nan
	bad[2].Size[0] = 0
	bad[3].Size[1] = nan
	bad[4].Transform[0] = 0
	s.p.Portals = bad
	if s.draw(t); s.r.stats.Portals.Views != 0 || len(s.r.portals.draws) != 0 {
		t.Errorf("broken portals draw: %+v", s.r.portals.draws)
	}
	// The views behind an opening give their memory back.
	s.p.Portals = []gfx.Portal{good}
	s.draw(t)
	if s.r.views[1].hdr == 0 {
		t.Fatal("no view behind the mirror")
	}
	s.p.Portals = nil
	s.r.views[1].idle = idlePortalFrames - 1
	if err := s.r.Render(s.p); err != nil {
		t.Fatal(err)
	}
	if s.r.views[1].hdr != 0 {
		t.Error("the view of a mirror that is gone keeps its targets")
	}
}

// A clip plane changes the depth of everything behind it, and nothing else.
func TestClipKeepsShading(t *testing.T) {
	sideBySide(t)
	s := newViewStage(t)
	s.toys()
	s.p.Instances[0].Transform = mgl32.Translate3D(0, -.1, 0).Mul4(mgl32.Scale3D(9, .1, 1.9))
	s.box(mgl32.Vec3{.5, .4, .3}, mgl32.Vec3{0, 2, -1}, mgl32.Vec3{9, 9, .1})
	s.p.Environment.NoAO = false
	s.p.Environment.Fog = gfx.VolumetricFog{Density: .05, Color: mgl32.Vec3{.4, .3, .2}, Steps: 24}
	for _, horizon := range []bool{false, true} {
		s.p.Environment.AO.Horizon = horizon
		v := &s.p.Views[0]
		v.Clip = mgl32.Vec4{}
		want := s.draw(t)
		// Slanted, between the camera and the first box.
		v.Clip = mgl32.Vec3{-.6, 0, -1}.Normalize().Vec4(2.6)
		got := s.draw(t)
		off := 0
		for y := range 96 {
			for x := range 128 {
				a, b := got(x, y), want(x, y)
				if b[0]|b[1]|b[2] != 0 && (max(a[0], b[0])-min(a[0], b[0]) > 3 || max(a[1], b[1])-min(a[1], b[1]) > 3) {
					off++
				}
			}
		}
		if off > 128 {
			t.Errorf("horizon %t: the clip plane changes %d pixels", horizon, off)
		}
	}
}

// Multisampling, temporal filters, scaling and ray tracing leave the image in
// a mirror where it is.
func TestVulkanPortalModes(t *testing.T) {
	if os.Getenv("GOD3_GFX_BACKEND") != string(gfx.BackendVulkan) {
		t.Skip("requires Vulkan")
	}
	s := newViewStage(t)
	s.toys()
	s.p.Portals = []gfx.Portal{{Transform: mgl32.Translate3D(0, 1, 0), Size: mgl32.Vec2{3, 2.4}}}
	want := s.draw(t)
	boxes := [][2]int{{53, 53}, {79, 45}, {93, 57}}
	for i, p := range boxes {
		if c := want(p[0], p[1]); c[i] <= max(c[(i+1)%3], c[(i+2)%3])+30 {
			t.Fatalf("%v at %v is not box %d of the mirror", c, p, i)
		}
	}
	look := func(name string) {
		t.Helper()
		var at func(x, y int) [3]byte
		for range 6 {
			at = s.draw(t)
		}
		for _, p := range boxes {
			a, b := at(p[0], p[1]), want(p[0], p[1])
			for c := range a {
				if d := int(a[c]) - int(b[c]); d < -40 || d > 40 {
					t.Errorf("%s: %v at %v, plainly drawn %v", name, a, p, b)
					break
				}
			}
		}
	}
	for _, mode := range []AntiAliasing{AAFXAA, AAMSAA4x, AAQuality, AATemporal, AATemporal4x} {
		if err := s.r.SetAntiAliasing(mode); err != nil {
			t.Fatal(err)
		}
		look(string(mode))
	}
	if err := s.r.SetResolutionScale(.5); err != nil {
		t.Fatal(err)
	}
	look("half resolution")
	if err := s.r.SetResolutionScale(1); err != nil {
		t.Fatal(err)
	}
	s.p.Environment.RayTracing = true
	s.p.Environment.NoAO = false
	look("traced rays")
	if !s.r.rt.on || s.r.views[1].rtOut != 0 {
		t.Errorf("rays %t, buffer %d behind the mirror", s.r.rt.on, s.r.views[1].rtOut)
	}
}

func TestClippedProjection(t *testing.T) {
	view := mgl32.LookAtV(mgl32.Vec3{1, 2, 5}, mgl32.Vec3{0, 1, 0}, mgl32.Vec3{0, 1, 0})
	n := mgl32.Vec3{.2, .1, -1}.Normalize()
	v := gfx.View{View: view, Proj: gfx.PerspectiveReverseZ(1, 1.5, .1), Clip: n.Vec4(1.5)}
	proj, inv := clippedProj(&v), v.Proj.Mul4(view).Inv()
	for _, xy := range [][2]float32{{-1, -1}, {.3, -.2}, {1, 1}, {0, .9}} {
		last := float32(2)
		for _, z := range []float32{.05, .02, .01, .001, 1e-5} {
			at := inv.Mul4x1(mgl32.Vec4{xy[0], xy[1], z, 1})
			world := at.Vec3().Mul(1 / at[3])
			a, b := v.Proj.Mul4(view).Mul4x1(world.Vec4(1)), proj.Mul4(view).Mul4x1(world.Vec4(1))
			if a[0] != b[0] || a[1] != b[1] || a[3] != b[3] {
				t.Fatalf("the clip plane moves %v from %v to %v", world, a, b)
			}
			side, depth := v.Clip.Dot(world.Vec4(1)), b[2]/b[3]
			if (side > .01 && depth > 1) || (side < -.01 && depth < 1) || depth < -1e-4 || depth >= last {
				t.Errorf("a point %.2f m past the plane has depth %v, one nearer %v", side, depth, last)
			}
			last = depth
		}
	}
}
