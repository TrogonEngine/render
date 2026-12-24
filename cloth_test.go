package render

import (
	"encoding/binary"
	"math"
	"strings"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// sheetMesh is a sheet in the XZ plane that faces up, about the origin.
func sheetMesh(w, d float32, nx, nz int) *gfx.MeshData {
	m := &gfx.MeshData{Label: "sheet", Format: gfx.MeshPosNormalUVTangent}
	for z := range nz + 1 {
		for x := range nx + 1 {
			u, v := float32(x)/float32(nx), float32(z)/float32(nz)
			m.Vertices = append(m.Vertices, (u-.5)*w, 0, (v-.5)*d, 0, 1, 0, u, v, 1, 0, 0, 1)
		}
	}
	for z := range nz {
		for x := range nx {
			i := uint32(z*(nx+1) + x)
			k := i + uint32(nx) + 1
			m.Indices = append(m.Indices, i, k, k+1, i, k+1, i+1)
		}
	}
	return m
}

// clothPoints returns the solved points of a cloth in its space.
func clothPoints(t testing.TB, c *Cloth) []mgl32.Vec3 {
	t.Helper()
	if c.solver != nil {
		return append([]mgl32.Vec3(nil), c.solver.x...)
	}
	data := make([]byte, 16*len(c.topology.particles))
	if err := c.r.dev.(gfx.BufferReader).ReadBuffer(c.compute.state, 0, data); err != nil {
		t.Fatal(err)
	}
	out := make([]mgl32.Vec3, len(c.topology.particles))
	for i := range out {
		out[i] = readStreamVec(data[16*i:])
	}
	return out
}

// bothCloths runs a test on the processor, and on the GPU if there is one.
func bothCloths(t *testing.T, f func(t *testing.T, cloth func(ClothDesc) *Cloth)) {
	for _, cpu := range []bool{true, false} {
		name := "compute"
		if cpu {
			name = "processor"
		}
		t.Run(name, func(t *testing.T) {
			s := newStage(t, 32, 32, Config{})
			if !cpu {
				needsCompute(t, s.r)
			}
			f(t, func(d ClothDesc) *Cloth {
				d.Processor = cpu
				c, err := s.r.NewCloth(d)
				if err != nil {
					t.Fatal(err)
				}
				if c.GPU() == cpu {
					t.Fatalf("the cloth is solved by the GPU: %v", c.GPU())
				}
				t.Cleanup(func() {
					if err := c.Close(); err != nil {
						t.Error(err)
					}
				})
				return c
			})
		})
	}
}

func stepCloth(t testing.TB, c *Cloth, from, to float64, fps int, frame func(at float64) ClothFrame) {
	t.Helper()
	for i := int(math.Round(from * float64(fps))); i <= int(math.Round(to*float64(fps))); i++ {
		f := frame(float64(i) / float64(fps))
		f.Seconds = float64(i) / float64(fps)
		if err := c.Step(f); err != nil {
			t.Fatal(err)
		}
	}
}

// backEdge pins the first row of a sheet.
func backEdge(nx int) (pins []ClothPin) {
	for i := range nx + 1 {
		pins = append(pins, ClothPin{Vertex: uint32(i)})
	}
	return pins
}

func TestClothTopology(t *testing.T) {
	m := sheetMesh(1, 1, 8, 8)
	// Split the middle column as a seam in the texture does.
	n := uint32(len(m.Vertices) / 12)
	for z := range 9 {
		v := m.Vertices[(z*9+4)*12:][:12]
		m.Vertices = append(m.Vertices, v...)
	}
	for i := 0; i < len(m.Indices); i += 3 {
		if cell := i / 6 % 8; cell >= 4 {
			for k := range 3 {
				if v := m.Indices[i+k]; v%9 == 4 {
					m.Indices[i+k] = n + v/9
				}
			}
		}
	}
	d := ClothDesc{Mesh: m, Pins: backEdge(8)}
	if err := d.defaults(); err != nil {
		t.Fatal(err)
	}
	topo, err := newClothTopology(m, &d)
	if err != nil {
		t.Fatal(err)
	}
	if len(topo.particles) != 81 || len(topo.vertices) != 90 {
		t.Errorf("%d points for %d vertices", len(topo.particles), len(topo.vertices))
	}
	if len(topo.colors) > 18 {
		t.Errorf("%d runs of constraints", len(topo.colors))
	}
	kinds := map[float32]int{}
	for _, run := range topo.colors {
		used := map[uint32]bool{}
		for _, c := range topo.constraints[run.First : run.First+run.Count] {
			if used[c.a] || used[c.b] {
				t.Fatal("a run moves one point twice")
			}
			used[c.a], used[c.b] = true, true
			kinds[c.soft]++
		}
	}
	// 9*8+8*9 threads less the 8 between pins, and two diagonals a cell.
	if kinds[1./4000] != 136 || kinds[1./200] != 128 {
		t.Errorf("the springs are %v", kinds)
	}
	for i, p := range topo.particles {
		if way := p.rest[2] + .5; p.hold == noParticle && (p.leash < way || p.leash > 1.1*way) {
			t.Errorf("point %d is on a leash of %v at %v", i, p.leash, way)
		}
	}
	var sum float32
	for _, p := range topo.particles {
		if p.inverseMass > 0 {
			sum += 1 / p.inverseMass
		}
	}
	if want := float32(.2 * 15 / 16); mgl32.Abs(sum-want) > 1e-4 {
		t.Errorf("the free part weighs %v, want %v", sum, want)
	}
}

func TestClothHangs(t *testing.T) {
	bothCloths(t, func(t *testing.T, cloth func(ClothDesc) *Cloth) {
		c := cloth(ClothDesc{Mesh: sheetMesh(1, 1, 16, 16), Pins: backEdge(16), Damping: 2})
		up := mgl32.Translate3D(3, 5, 0)
		stepCloth(t, c, 0, 5, 60, func(float64) ClothFrame { return ClothFrame{Attachments: []mgl32.Mat4{up}} })
		for i, p := range clothPoints(t, c) {
			want := mgl32.Vec3{3 + float32(i%17)/16 - .5, 5 - float32(i/17)/16, -.5}
			if d := p.Sub(want).Len(); d > .03 {
				t.Fatalf("point %d hangs at %v, want %v", i, p, want)
			}
		}
		if got := c.Transform().Col(3).Vec3(); got != (mgl32.Vec3{2.5, 5, -.5}) {
			t.Errorf("drawn about %v, want the first pin", got)
		}
	})
}

// A cape that is dragged around ends in the same place at any frame rate. A
// sheet that buckles is chaotic, so single points may differ more.
func TestClothFrameRate(t *testing.T) {
	bothCloths(t, func(t *testing.T, cloth func(ClothDesc) *Cloth) {
		run := func(fps int) []mgl32.Vec3 {
			c := cloth(ClothDesc{Mesh: sheetMesh(.8, 1, 12, 15), Pins: backEdge(12)})
			stepCloth(t, c, 0, 1.5, fps, func(at float64) ClothFrame {
				s, k := math.Sincos(2 * at)
				return ClothFrame{Attachments: []mgl32.Mat4{mgl32.Translate3D(float32(1-k), 0, float32(s)).Mul4(mgl32.HomogRotate3DY(float32(.7 * at)))},
					Wind: mgl32.Vec3{2, 0, 1}, Gust: .5}
			})
			return clothPoints(t, c)
		}
		want := run(120)
		for _, fps := range []int{24, 60, 90, 240} {
			var mean float32
			for i, p := range run(fps) {
				mean += p.Sub(want[i]).Len() / float32(len(want))
			}
			if mean > .01 {
				t.Errorf("at %d frames a second the points are %v m off", fps, mean)
			}
		}
	})
}

func TestClothDrapes(t *testing.T) {
	bothCloths(t, func(t *testing.T, cloth func(ClothDesc) *Cloth) {
		c := cloth(ClothDesc{Mesh: sheetMesh(1.6, 1.6, 32, 32), Start: mgl32.Translate3D(0, 1.05, 0), Damping: 1})
		table := ClothCollider{Position: mgl32.Vec3{0, .97, 0}, Half: mgl32.Vec3{.48, .01, .48}, Radius: .02, Friction: .6}
		stepCloth(t, c, 0, 3, 60, func(float64) ClothFrame { return ClothFrame{Colliders: []ClothCollider{table}} })
		points := clothPoints(t, c)
		var low float32 = 9
		for i, p := range points {
			d := p.Sub(table.Position)
			q := mgl32.Vec3{max(mgl32.Abs(d[0])-.48, 0), max(mgl32.Abs(d[1])-.01, 0), max(mgl32.Abs(d[2])-.48, 0)}
			if q.Len() < .0295 {
				t.Fatalf("point %d at %v is in the table", i, p)
			}
			low = min(low, p[1])
		}
		middle := points[16*33+16]
		if middle.Sub(mgl32.Vec3{0, 1.01, 0}).Len() > .02 {
			t.Errorf("the middle lies at %v", middle)
		}
		if low > .72 || low < .45 {
			t.Errorf("the corners hang down to %v", low)
		}
	})
}

// A capsule that swings through a sheet carries it along, whatever the order
// of the bodies is.
func TestClothMovingBody(t *testing.T) {
	bothCloths(t, func(t *testing.T, cloth func(ClothDesc) *Cloth) {
		c := cloth(ClothDesc{Mesh: sheetMesh(1, 1, 20, 20), Pins: backEdge(20)})
		down := mgl32.HomogRotate3DX(math.Pi / 2) // hangs from the start
		frame := func(at float64) ClothFrame {
			z := float32(-.3 + .8*min(at, 1))
			leg := ClothCapsule(mgl32.Vec3{-.7, -.2, z}, mgl32.Vec3{.7, -.2, z}, .08, .3)
			leg.ID = 7
			far := ClothCollider{ID: 9, Position: mgl32.Vec3{9, 9, 9}, Radius: 1}
			list := []ClothCollider{leg, far}
			if int(at*60)%2 == 1 {
				list = []ClothCollider{far, leg}
			}
			return ClothFrame{Attachments: []mgl32.Mat4{down}, Colliders: list}
		}
		stepCloth(t, c, 0, 1, 60, frame)
		pushed := float32(-9)
		for i, p := range clothPoints(t, c) {
			if d := (mgl32.Vec2{p[1] + .2, p[2] - .5}).Len(); mgl32.Abs(p[0]) < .5 && d < .0895 {
				t.Fatalf("point %d at %v is in the leg", i, p)
			}
			pushed = max(pushed, p[2])
		}
		if pushed < .55 {
			t.Errorf("the sheet is pushed to %v, want beyond the leg", pushed)
		}
	})
}

func TestClothWind(t *testing.T) {
	bothCloths(t, func(t *testing.T, cloth func(ClothDesc) *Cloth) {
		lift := func(weight float32, wind mgl32.Vec3) (x, spread float32) {
			// A flag: its hoist is the pole, along Y.
			c := cloth(ClothDesc{Mesh: sheetMesh(.8, 1.2, 10, 15), Pins: backEdge(10), Weight: weight, Damping: 1})
			up := mgl32.HomogRotate3DY(math.Pi / 2).Mul4(mgl32.HomogRotate3DZ(math.Pi / 2))
			frame := func(float64) ClothFrame {
				return ClothFrame{Attachments: []mgl32.Mat4{up}, Wind: wind, Gust: .4}
			}
			stepCloth(t, c, 0, 4, 60, frame)
			var lo, hi float32 = 9, -9
			for k := range 8 {
				at := 4 + float64(k)*.15
				stepCloth(t, c, at+1./60, at+.15, 60, frame)
				p := clothPoints(t, c)[15*11+5]
				x, lo, hi = x+p[0]/8, min(lo, p[2]), max(hi, p[2])
			}
			return x, hi - lo
		}
		light, flutter := lift(.12, mgl32.Vec3{3, 0, 0})
		heavy, _ := lift(1.2, mgl32.Vec3{3, 0, 0})
		calm, still := lift(.12, mgl32.Vec3{})
		if light < heavy+.4 || light < calm+.4 {
			t.Errorf("the free end is at %v, at %v if it is heavy and at %v without wind", light, heavy, calm)
		}
		if flutter < .02 || flutter < 2*still {
			t.Errorf("it flutters by %v, and by %v without wind", flutter, still)
		}
	})
}

// A strip that falls on itself keeps its layers apart.
func TestClothFolds(t *testing.T) {
	bothCloths(t, func(t *testing.T, cloth func(ClothDesc) *Cloth) {
		nearest := func(folds bool) float32 {
			c := cloth(ClothDesc{Mesh: sheetMesh(.3, 1.2, 9, 36), Start: mgl32.Translate3D(0, .62, 0).Mul4(mgl32.HomogRotate3DX(1.5)), SelfCollision: folds})
			floor := ClothCollider{Position: mgl32.Vec3{0, -1, 0}, Half: mgl32.Vec3{5, 1, 5}, Friction: .5}
			stepCloth(t, c, 0, 2, 60, func(float64) ClothFrame { return ClothFrame{Colliders: []ClothCollider{floor}} })
			points := clothPoints(t, c)
			least := float32(9)
			for i, p := range points {
				for j := range i {
					if c.topology.particles[i].rest.Sub(c.topology.particles[j].rest).Len() > .1 {
						least = min(least, p.Sub(points[j]).Len())
					}
				}
			}
			return least
		}
		with, without := nearest(true), nearest(false)
		if with < .015 || with < 1.3*without {
			t.Errorf("the layers are %v apart, and %v without collisions", with, without)
		}
	})
}

// The shader and the processor do the same.
func TestClothBackendsAgree(t *testing.T) {
	s := newStage(t, 32, 32, Config{})
	needsCompute(t, s.r)
	var got [2][]mgl32.Vec3
	var drawn [2][]byte
	for i := range got {
		c, err := s.r.NewCloth(ClothDesc{Mesh: sheetMesh(1, 1, 14, 14), Pins: []ClothPin{{Vertex: 0}, {Vertex: 14, Attachment: 1}}, SelfCollision: true, Processor: i == 0})
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		stepCloth(t, c, 0, .8, 50, func(at float64) ClothFrame {
			a := mgl32.Translate3D(float32(at), 1, 0)
			b := a.Mul4(mgl32.HomogRotate3DZ(float32(at) * .3))
			return ClothFrame{Attachments: []mgl32.Mat4{a, b}, Wind: mgl32.Vec3{3, 0, 2}, Gust: 1,
				Colliders: []ClothCollider{{Position: mgl32.Vec3{0, -.2, .3}, Radius: .2, Friction: .3}, {Position: mgl32.Vec3{.4, -.5, 0}, Half: mgl32.Vec3{.2, .1, .2}, Rotation: mgl32.QuatRotate(float32(at), mgl32.Vec3{0, 1, 0})}}}
		})
		got[i] = clothPoints(t, c)
		m, _ := s.r.meshes.Get(meshHandle(c.id))
		drawn[i] = make([]byte, len(c.topology.vertices)*meshVertexStride)
		if err := s.r.dev.(gfx.BufferReader).ReadBuffer(m.vbuf, 0, drawn[i]); err != nil {
			t.Fatal(err)
		}
	}
	var worst float32
	for i, p := range got[0] {
		worst = max(worst, p.Sub(got[1][i]).Len())
	}
	if worst > .02 {
		t.Errorf("the two ways are %v m apart", worst)
	}
	for v := 0; v < len(drawn[0]); v += meshVertexStride {
		a, b := drawn[0][v:], drawn[1][v:]
		if n, m := readStreamVec(a[12:]), readStreamVec(b[12:]); n.Dot(m) < .9 || mgl32.Abs(m.Len()-1) > 1e-3 {
			t.Fatalf("vertex %d has the normals %v and %v", v/meshVertexStride, n, m)
		}
		if n, m := readStreamVec(a[32:]), readStreamVec(b[32:]); n.Dot(m) < .9 || mgl32.Abs(m.Len()-1) > 1e-3 || mgl32.Abs(m.Dot(readStreamVec(b[12:]))) > 1e-3 {
			t.Fatalf("vertex %d has the tangents %v and %v", v/meshVertexStride, n, m)
		}
	}
}

func TestClothRefuses(t *testing.T) {
	s := newStage(t, 32, 32, Config{})
	fan := &gfx.MeshData{Format: gfx.MeshPosNormal, Vertices: []float32{0, 0, 0, 0, 1, 0}}
	for i := range 90 {
		a, b := math.Sincos(float64(i) * math.Pi / 45)
		fan.Vertices = append(fan.Vertices, float32(a), 0, float32(b), 0, 1, 0)
		fan.Indices = append(fan.Indices, 0, uint32(i+1), uint32((i+1)%90+1))
	}
	skinned := sheetMesh(1, 1, 2, 2)
	skinned.Skin = make([]gfx.Influence, 9)
	fin := sheetMesh(1, 1, 1, 1)
	fin.Vertices = append(fin.Vertices, 0, 1, 0, 0, 1, 0, 0, 0, 1, 0, 0, 1)
	fin.Indices = append(fin.Indices, 0, 3, 4)
	for name, c := range map[string]struct {
		d    ClothDesc
		want string
	}{
		"no mesh":  {ClothDesc{}, "plain mesh"},
		"a skin":   {ClothDesc{Mesh: skinned}, "plain mesh"},
		"a fan":    {ClothDesc{Mesh: fan}, "neighbours"},
		"a fin":    {ClothDesc{Mesh: fin}, "share an edge"},
		"a pin":    {ClothDesc{Mesh: sheetMesh(1, 1, 2, 2), Pins: []ClothPin{{Vertex: 9}}}, "vertex 9"},
		"a weight": {ClothDesc{Mesh: sheetMesh(1, 1, 2, 2), Weight: -1}, "positive"},
		"steps":    {ClothDesc{Mesh: sheetMesh(1, 1, 2, 2), Steps: 17}, "16 steps"},
	} {
		if _, err := s.r.NewCloth(c.d); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	c, err := s.r.NewCloth(ClothDesc{Mesh: sheetMesh(1, 1, 2, 2), Pins: []ClothPin{{Vertex: 0, Attachment: 2}}})
	if err != nil {
		t.Fatal(err)
	}
	nan := float32(math.NaN())
	one := make([]mgl32.Mat4, 3)
	for name, f := range map[string]ClothFrame{
		"attachments": {Attachments: one[:2]}, "time": {Attachments: one, Seconds: math.NaN()}, "wind": {Attachments: one, Wind: mgl32.Vec3{nan}},
		"bodies": {Attachments: one, Colliders: make([]ClothCollider, 33)}, "a body": {Attachments: one, Colliders: []ClothCollider{{Radius: -1}}},
	} {
		if c.Step(f) == nil {
			t.Errorf("a step with wrong %s went through", name)
		}
	}
	if err := c.Close(); err != nil {
		t.Error(err)
	}
	if err := c.Step(ClothFrame{Attachments: one}); err == nil {
		t.Error("a closed cloth took a step")
	}
}

// A cloth is drawn where it is, lit from its live normals, with a shadow and
// with the velocity of its own points.
func TestClothIsDrawn(t *testing.T) {
	sideBySide(t)
	const w, h = 96, 96
	s := newStage(t, w, h, Config{AntiAliasing: AATemporal})
	r := s.r
	c, err := r.NewCloth(ClothDesc{Mesh: sheetMesh(1, 1, 16, 16), Pins: backEdge(16), Damping: 1})
	if err != nil {
		t.Fatal(err)
	}
	white, err := r.CreateMaterial(&gfx.MaterialDesc{Label: "cloth", DoubleSided: true, Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, 1}, Roughness: 1}})
	if err != nil {
		t.Fatal(err)
	}
	floor := s.mesh(boxMesh())
	s.p.Sun = gfx.DirectionalLight{Direction: mgl32.Vec3{0, -1, -.6}.Normalize(), Color: mgl32.Vec3{3, 3, 3}, Shadows: true}
	s.p.Views[0].Lens.MotionBlur = 1
	s.p.Views[0].View = mgl32.LookAtV(mgl32.Vec3{0, 0, 3}, mgl32.Vec3{0, -.4, 0}, mgl32.Vec3{0, 1, 0})
	frame := func(i int) *gfx.FramePacket {
		at := float64(i) / 60
		// It starts as a level sheet at half a metre and falls about its
		// back edge.
		if err := c.Step(ClothFrame{Seconds: at, Attachments: []mgl32.Mat4{mgl32.Translate3D(0, .5, .5)}}); err != nil {
			t.Fatal(err)
		}
		s.p.Frame++
		s.p.Instances = []gfx.Instance{
			{Mesh: c.Mesh(), Material: white, Color: mgl32.Vec4{1, 1, 1, 1}, Transform: c.Transform(), MotionID: 1},
			{Mesh: floor, Material: white, Color: mgl32.Vec4{1, 1, 1, 1}, Transform: mgl32.Translate3D(0, -1.5, 0).Mul4(mgl32.Scale3D(8, .2, 8)), MotionID: 2},
		}
		return s.p
	}
	for i := range 14 {
		frame(i)
		s.draw()
	}
	m, _ := r.meshes.Get(meshHandle(c.Mesh()))
	if !m.streamed() {
		t.Error("the renderer does not know that the vertices move")
	}
	if !r.dev.Caps().Backend.DesktopCompute() {
		return
	}
	project := func(p mgl32.Vec3) mgl32.Vec2 {
		q := s.p.Views[0].Proj.Mul4(s.p.Views[0].View).Mul4x1(p.Vec4(1))
		return mgl32.Vec2{q[0] / q[3], q[1] / q[3]}
	}
	// A point near the free edge falls, and the pins stand still.
	const point = 14*17 + 8
	was := project(clothPoints(t, c)[point])
	frame(14)
	s.draw()
	now := project(clothPoints(t, c)[point])
	velocity := make([]byte, w*h*8)
	if err := r.dev.ReadTextureRegion(r.views[0].taa.velocity, w, h, velocity); err != nil {
		t.Fatal(err)
	}
	at := func(p mgl32.Vec2) float32 {
		x, y := int((p[0]*.5+.5)*w), int((.5-p[1]*.5)*h)
		return halfFloat(binary.LittleEndian.Uint16(velocity[8*(y*w+x)+2:]))
	}
	fall, seen := mgl32.Abs(now[1]-was[1]), mgl32.Abs(at(now))
	if fall < .01 || mgl32.Abs(seen-fall) > .25*fall {
		t.Errorf("near the free edge the velocity is %v, and the point moves by %v", seen, fall)
	}
	if v := at(project(mgl32.Vec3{0, .49, 0})); mgl32.Abs(v) > .1*fall {
		t.Errorf("beside the pins the velocity is %v", v)
	}
}

// BenchmarkCloth steps a sheet of 65 by 65 points by a frame of a sixtieth
// and waits for the GPU at the end.
func BenchmarkCloth(b *testing.B) {
	for name, folds := range map[string]bool{"plain": false, "folds": true} {
		b.Run(name, func(b *testing.B) {
			s := newStage(b, 32, 32, Config{})
			c, err := s.r.NewCloth(ClothDesc{Mesh: sheetMesh(1.5, 1.5, 64, 64), Pins: backEdge(64), SelfCollision: folds})
			if err != nil {
				b.Fatal(err)
			}
			hold := []mgl32.Mat4{mgl32.Ident4()}
			frame := func(float64) ClothFrame {
				return ClothFrame{Attachments: hold, Wind: mgl32.Vec3{2, 0, 1}, Colliders: make([]ClothCollider, 12)}
			}
			for i := 0; b.Loop(); i++ {
				stepCloth(b, c, float64(i)/60, float64(i)/60, 60, frame)
			}
			clothPoints(b, c)
		})
	}
}
