package render

import (
	"bytes"
	"errors"
	"math"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
	"github.com/trogonengine/render/testscene"
)

func TestVolumesNeedCompute(t *testing.T) {
	r, d := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, d)
	if _, err := r.CreateVolume(block(t, 1, gfx.VolumePoint{Density: 1})); !errors.Is(err, gfx.ErrUnsupported) {
		t.Fatal(err)
	}
	if _, err := r.NewSmoke(SmokeConfig{}); !errors.Is(err, gfx.ErrUnsupported) {
		t.Fatal(err)
	}
	if _, err := r.NewSmoke(SmokeConfig{Grid: 4}); err == nil || errors.Is(err, gfx.ErrUnsupported) {
		t.Fatal(err)
	}
}

// Freed ranges join, so that the pool does not break up into pieces.
func TestVolumePoolRanges(t *testing.T) {
	r := &Renderer{}
	r.limits.MaxStorageBufferBindingSize, r.limits.MaxBufferSize = 1<<30, 1<<30
	s := &plumeState{words: 1000, free: []plumeRange{{0, 1000}}}
	var got []plumeRange
	for _, n := range []uint32{100, 99, 301, 400} {
		a, err := s.reserve(r, n)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, a)
	}
	for i, a := range got[1:] {
		if a.first != got[i].first+got[i].words || a.words%4 != 0 {
			t.Fatal(got)
		}
	}
	for _, i := range []int{1, 3, 0, 2} {
		s.release(got[i])
	}
	if !slices.Equal(s.free, []plumeRange{{0, 1000}}) {
		t.Fatal(s.free)
	}
}

// block is a volume with the same value everywhere, from -1 to 1.
func block(t *testing.T, bricks uint32, v gfx.VolumePoint) *gfx.VolumeData {
	t.Helper()
	d, err := gfx.NewVolumeData("block", [3]uint32{bricks, bricks, bricks}, mgl32.Vec3{-1, -1, -1}, mgl32.Vec3{1, 1, 1}, func(_ [3]uint32, p *[gfx.VolumeBrickPoints]gfx.VolumePoint) bool {
		for i := range p {
			p[i] = v
		}
		return true
	})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

type readableStorage struct{ gfx.Device }

func (d readableStorage) CreateBuffer(desc *gfx.BufferDesc) (gfx.BufferID, error) {
	c := *desc
	if c.Usage&gfx.BufferStorage != 0 {
		c.Usage |= gfx.BufferCopySrc
	}
	return d.Device.CreateBuffer(&c)
}

func volumeStage(t *testing.T, cfg Config) *stage {
	t.Helper()
	if os.Getenv("GOD3_GFX_BACKEND") != "vulkan" {
		t.Skip("requires Vulkan")
	}
	cfg.NoBackgroundPrewarm, cfg.DisableRayTracing = true, true
	s := newStage(t, 64, 64, cfg)
	s.p.Environment.Exposure = 1
	return s
}

func (s *stage) volume(d *gfx.VolumeData) gfx.VolumeID {
	s.t.Helper()
	id, err := s.r.CreateVolume(d)
	if err != nil {
		s.t.Fatal(err)
	}
	return id
}

func within(a, b, within float32) bool { return mgl32.Abs(a-b) <= within }

// Light through volumes follows Beer's law, whatever overlaps, however a
// volume is turned, and in any order. A pane inside is dimmed by what is
// in front of it, and what is behind shows through it.
func TestVulkanVolumeAbsorption(t *testing.T) {
	for _, aa := range []AntiAliasing{AAOff, AAMSAA4x, AATemporal} {
		s := volumeStage(t, Config{AntiAliasing: aa})
		wall := gfx.Instance{Mesh: s.mesh(testscene.CubeMesh()), Material: s.unlit(mgl32.Vec4{1, 1, 1, 1}), Color: mgl32.Vec4{1, 1, 1, 1},
			Transform: mgl32.Translate3D(0, 0, -12).Mul4(mgl32.Scale3D(30, 30, .1))}
		pane, err := s.r.CreateMaterial(&gfx.MaterialDesc{Label: "pane", Features: []string{"UNLIT"}, Alpha: gfx.AlphaBlend, Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 0, 0, .5}, Roughness: 1}})
		if err != nil {
			t.Fatal(err)
		}
		id := s.volume(block(t, 3, gfx.VolumePoint{Density: .5}))
		at := func(z, scale float32) gfx.Volume {
			return gfx.Volume{Volume: id, Albedo: mgl32.Vec3{1e-6, 1e-6, 1e-6}, Transform: mgl32.Translate3D(0, 0, z).Mul4(mgl32.Scale3D(1, 1, scale))}
		}
		look := func(v ...gfx.Volume) mgl32.Vec3 {
			t.Helper()
			s.p.Volumes = v
			return s.settle(3)[32*64+32]
		}
		s.p.Instances = []gfx.Instance{wall}
		clear := look()
		for _, c := range []struct {
			name  string
			v     []gfx.Volume
			depth float64 // optical
		}{
			{"one", []gfx.Volume{at(-6, 1)}, 1},
			{"deep", []gfx.Volume{at(-6, 2)}, 2},
			{"apart", []gfx.Volume{at(-4, 1), at(-8, 1)}, 2},
			{"overlapping", []gfx.Volume{at(-6, 1), at(-7, 1)}, 2},
			{"other order", []gfx.Volume{at(-7, 1), at(-6, 1)}, 2},
			{"behind the wall", []gfx.Volume{at(-14, 1)}, 0},
			{"half in the wall", []gfx.Volume{at(-11.9, 1)}, .5},
			{"around the camera", []gfx.Volume{at(0, 2)}, 1},
		} {
			got, want := look(c.v...)[0], clear[0]*float32(math.Exp(-c.depth))
			if !within(got, want, .02) {
				t.Errorf("%v %s: %v, want %v", aa, c.name, got, want)
			}
		}
		s.p.Instances = append(s.p.Instances, gfx.Instance{Mesh: wall.Mesh, Material: pane, Color: mgl32.Vec4{1, 1, 1, 1},
			Transform: mgl32.Translate3D(0, 0, -6).Mul4(mgl32.Scale3D(5, 5, .001))})
		bare := look()
		got := look(at(-6, 2))
		// Depth 1 in front of the pane and 1 behind it.
		half := float32(math.Exp(-1))
		red := bare[0] - bare[1] // the pane's own light; the rest comes from the wall
		if want := (mgl32.Vec3{(red + bare[1]*half) * half, bare[1] * half * half, bare[2] * half * half}); got.Sub(want).Len() > .03 {
			t.Errorf("%v pane: %v, want %v without volume %v", aa, got, want, bare)
		}
		if st := s.r.stats.Volumes; st.Drawn != 1 || st.Overflow != 0 || st.Bytes == 0 {
			t.Errorf("%+v", st)
		}
	}
}

// One volume shades another and the floor from the sun, and fire lights the
// smoke beside it.
func TestVulkanVolumesLightEachOther(t *testing.T) {
	s := volumeStage(t, Config{AntiAliasing: AAOff})
	s.p.Environment.Intensity = .00001
	s.looksDown(8)
	s.put(testscene.CubeMesh(), matte(.8), mgl32.Vec3{0, -.5, 0}, mgl32.Vec3{20, .5, 20})
	s.p.Sun = gfx.DirectionalLight{Direction: mgl32.Vec3{1, -1, 0}, Color: mgl32.Vec3{3, 3, 3}}
	smoke := s.volume(block(t, 2, gfx.VolumePoint{Density: 1}))
	fire := s.volume(block(t, 2, gfx.VolumePoint{Emission: 1}))
	put := func(id gfx.VolumeID, x, y, size float32) gfx.Volume {
		return gfx.Volume{Volume: id, Transform: mgl32.Translate3D(x, y, 0).Mul4(mgl32.Scale3D(size, size, size)), Density: 2}
	}
	draw := func(v ...gfx.Volume) []mgl32.Vec3 {
		s.p.Volumes = v
		return s.settle(2)
	}
	lum := func(px []mgl32.Vec3, x float32) float32 { return around(px, s.floorPixel(x, 0), s.w, 1)[1] }

	bare := draw()
	low := put(smoke, 1, .5, .4)
	one := draw(low)
	// The sun comes down along +x: the shadow is beyond the smoke.
	if got, was := lum(one, 2.1), lum(bare, 2.1); got > .6*was {
		t.Fatal("no shadow on the floor", got, was)
	}
	if got, was := lum(one, -1), lum(bare, -1); !within(got, was, .01*was) {
		t.Fatal("shadow towards the sun", got, was)
	}
	high := put(smoke, -.5, 2, .5) // up the sun's ray through the low one
	if a, b := lum(one, 1), lum(draw(low, high), 1); b > .6*a {
		t.Fatal("no shadow on the other volume", a, b)
	}

	s.p.Sun = gfx.DirectionalLight{}
	dark := lum(draw(low), 1)
	flame := put(fire, -.3, .5, .4)
	flame.Emission = mgl32.Vec3{30, 10, 2}
	lit := around(draw(low, flame), s.floorPixel(1, 0), s.w, 1)
	if lit[1] < dark+.02 || lit[0] < 2*lit[1] {
		t.Fatal("fire does not light the smoke", dark, lit)
	}
	s.p.Lights = []gfx.Light{{Position: mgl32.Vec3{1, 2, 0}, Color: mgl32.Vec3{0, 1, 0}, Intensity: 10, Range: 6}}
	if a := lum(draw(low), 1); a < dark+.05 {
		t.Fatal("a lamp does not light the smoke", dark, a)
	}
}

// A larger volume in place of a small one, past the pool's first size, keeps
// what the other volumes hold. A budget that is spent is an error.
func TestVulkanVolumeBudget(t *testing.T) {
	if os.Getenv("GOD3_GFX_BACKEND") != "vulkan" {
		t.Skip("requires Vulkan")
	}
	s := volumeStage(t, Config{AntiAliasing: AAOff, VolumeMemory: 40 << 20})
	dev := s.r.dev
	s.r.dev = readableStorage{dev}
	defer func() { s.r.dev = dev }()
	small := s.volume(block(t, 2, gfx.VolumePoint{Density: 1}))
	read := func() []byte {
		v, _ := s.r.plumes.volumes.Get(volumeHandle(small))
		out := make([]byte, v.at.words*4)
		if err := dev.(gfx.BufferReader).ReadBuffer(s.r.plumes.pool, uint64(v.at.first)*4, out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	before := read()
	if len(bytes.Trim(before, "\x00")) == 0 {
		t.Fatal("empty volume")
	}
	other := s.volume(block(t, 1, gfx.VolumePoint{Density: 1}))
	if err := s.r.UpdateVolume(other, block(t, 18, gfx.VolumePoint{Density: 1})); err != nil { // 17 MB
		t.Fatal(err)
	}
	if s.r.plumes.words <= firstPlumePool/4 || !bytes.Equal(before, read()) {
		t.Fatal("the pool lost a volume", s.r.plumes.words)
	}
	if _, err := s.r.CreateVolume(block(t, 24, gfx.VolumePoint{Density: 1})); err == nil || !strings.Contains(err.Error(), "VolumeMemory") {
		t.Fatal(err)
	}
	if err := errors.Join(s.r.DestroyVolume(small), s.r.DestroyVolume(other)); err != nil {
		t.Fatal(err)
	}
	if len(s.r.plumes.free) != 1 || s.r.plumes.free[0].words != s.r.plumes.words {
		t.Fatal("leaked", s.r.plumes.free)
	}
	if err := s.r.DestroyVolume(other); !errors.Is(err, gfx.ErrInvalidHandle) {
		t.Fatal(err)
	}
	s.p.Volumes = []gfx.Volume{{Volume: other, Transform: mgl32.Ident4()}}
	s.draw() // a stale volume is left out
}

func TestVulkanSmokeVolumes(t *testing.T) {
	s := volumeStage(t, Config{AntiAliasing: AAOff})
	dev := s.r.dev
	s.r.dev = readableStorage{dev}
	defer func() { s.r.dev = dev }()
	const n = 33
	step := func(x float32) SmokeStep {
		return SmokeStep{Min: mgl32.Vec3{x - 1.5, -1.5, -7}, Width: 3, Seconds: 1. / 30, Sources: []SmokeSource{{Position: mgl32.Vec3{x, -.9, -5.5}, Radius: .4, Heat: 20, Density: 9, Updraft: 5}}}
	}
	var smoke [3]*Smoke
	for i := range smoke {
		var err error
		if smoke[i], err = s.r.NewSmoke(SmokeConfig{Grid: n}); err != nil {
			t.Fatal(err)
		}
	}
	read := func(k *Smoke) ([]byte, float64, float64) {
		v, _ := s.r.plumes.volumes.Get(volumeHandle(k.id))
		out := make([]byte, n*n*n*4)
		if err := dev.(gfx.BufferReader).ReadBuffer(s.r.plumes.pool, uint64(v.at.first+64)*4, out); err != nil {
			t.Fatal(err)
		}
		var mass, high float64
		for i := range n * n * n {
			d := float64(uint32(out[4*i]) | uint32(out[4*i+1])<<8)
			mass += d
			high += d * float64(i/n%n)
		}
		return out, mass, high / max(mass, 1)
	}
	if err := smoke[0].Step(SmokeStep{Width: 3}); err == nil {
		t.Fatal("accepted a step of no time")
	}
	run := func(k *Smoke, x float32, steps int) {
		for range steps {
			if err := k.Step(step(x)); err != nil {
				t.Fatal(err)
			}
		}
	}
	run(smoke[0], -1, 10)
	_, early, low := read(smoke[0])
	run(smoke[0], -1, 30)
	run(smoke[1], 1, 40)
	a, mass, high := read(smoke[0])
	b, _, _ := read(smoke[1])
	if c, none, _ := read(smoke[2]); none != 0 || len(c) == 0 {
		t.Fatal("smoke in a field that has not run")
	}
	if early <= 0 || mass <= early || high < low+3 {
		t.Fatal("smoke does not rise", early, mass, low, high)
	}
	if !bytes.Equal(a, b) {
		t.Fatal("the same steps gave different smoke")
	}
	// Both show, the one that has not run does not.
	for _, k := range smoke {
		k.Append(s.p)
	}
	if len(s.p.Volumes) != 2 {
		t.Fatal(len(s.p.Volumes))
	}
	px := s.settle(1)
	bright := func(x float32) float32 {
		c := s.p.Views[0].Proj.Mul4x1(mgl32.Vec4{x, -.7, -5.5, 1})
		return around(px, int((.5-.5*c[1]/c[3])*64)*64+int((.5+.5*c[0]/c[3])*64), 64, 1)[0]
	}
	if l, r := bright(-1), bright(1); l < .5 || r < .5 || bright(0) > .5*l {
		t.Fatal("two fires do not show", l, bright(0), r)
	}
	// Smoke leaves a box without sources.
	calm := step(-1)
	calm.Sources = nil
	for range 240 {
		if err := smoke[0].Step(calm); err != nil {
			t.Fatal(err)
		}
	}
	if _, left, _ := read(smoke[0]); left > .1*mass {
		t.Fatal("smoke does not clear", left, mass)
	}
	s.p.Volumes = nil
	for _, k := range smoke {
		if err := k.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if s.r.plumes.simulated != 0 || s.r.plumes.volumes.Len() != 0 {
		t.Fatal("leaked smoke")
	}
	if err := smoke[0].Step(step(0)); !errors.Is(err, gfx.ErrClosed) {
		t.Fatal(err)
	}
}

// A mirror shows the volume that floats in front of it, behind the camera.
func TestVulkanVolumeInMirror(t *testing.T) {
	s := volumeStage(t, Config{AntiAliasing: AAOff})
	s.p.Environment.Intensity = .00001
	s.p.Portals = []gfx.Portal{{Transform: mgl32.Translate3D(0, 0, -3), Size: mgl32.Vec2{4, 4}}}
	fire := s.volume(block(t, 2, gfx.VolumePoint{Emission: 1}))
	put := func(z float32) []gfx.Volume {
		return []gfx.Volume{{Volume: fire, Transform: mgl32.Translate3D(0, 0, z), Emission: mgl32.Vec3{2, 0, 0}}}
	}
	dark := s.settle(3)[32*64+32]
	s.p.Volumes = put(3)
	if got := s.settle(3)[32*64+32]; got[0] < dark[0]+.5 {
		t.Fatal("not in the mirror", dark, got)
	}
	s.p.Volumes = put(-6)
	if got := s.settle(3)[32*64+32]; got[0] > dark[0]+.05 {
		t.Fatal("shows from behind the mirror", dark, got)
	}
}
