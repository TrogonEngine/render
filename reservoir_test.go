package render

import (
	"encoding/binary"
	"strings"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/testscene"
)

type readReservoirs struct{ gfx.Device }

func (r readReservoirs) CreateBuffer(desc *gfx.BufferDesc) (gfx.BufferID, error) {
	copy := *desc
	if strings.HasSuffix(copy.Label, ".rt") {
		copy.Usage |= gfx.BufferCopySrc
	}
	return r.Device.CreateBuffer(&copy)
}

func TestReservoirReflection(t *testing.T) {
	s := newStage(t, 35, 33, Config{AntiAliasing: AATemporal, RayReservoirs: true})
	p := s.p
	p.Environment.RayTracing = true
	p.Environment.Intensity = .001
	p.Environment.Exposure = 1
	white := mgl32.Vec4{1, 1, 1, 1}
	m, err := s.r.CreateMaterial(&gfx.MaterialDesc{Params: gfx.MaterialParams{BaseColor: white, Metallic: 1, Roughness: .04}})
	if err != nil {
		t.Fatal(err)
	}
	cube := s.mesh(testscene.CubeMesh())
	p.Instances = []gfx.Instance{
		{Mesh: cube, Material: m, Transform: mgl32.Translate3D(0, 0, -3).Mul4(mgl32.Scale3D(3, 3, .1)), Color: white},
		{Mesh: cube, Transform: mgl32.Translate3D(0, 0, 7).Mul4(mgl32.Scale3D(3, 3, .1)), Color: white},
	}
	set := func(n int) {
		p.Lights = nil
		for range n {
			p.Lights = append(p.Lights, gfx.Light{Position: mgl32.Vec3{0, 0, 4}, Range: 5, Color: mgl32.Vec3{1, .1, .01}, Intensity: 8 / float32(n)})
		}
	}
	draw := func() int { p.Frame++; return int(s.draw().NRGBAAt(17, 16).R) }
	set(1)
	dev := s.r.dev
	s.r.dev = readReservoirs{dev}
	reference := draw()
	s.r.dev = dev
	set(16)
	for iteration := range 3 {
		bank := s.r.frame.ReservoirBank
		if got := draw(); reference < 60 || got < reference-12 || got > reference+12 || bank == s.r.frame.ReservoirBank || s.r.frame.RayLightCount != 16 || s.r.frame.RayHistory != 1 {
			t.Fatalf("one light %d, sampled %d, bank %d -> %d, count %d", reference, got, bank, s.r.frame.ReservoirBank, s.r.frame.RayLightCount)
		}
		if dev.Caps().Backend == gfx.BackendVulkan {
			// Eight fresh candidates, then temporal and two spatial
			// reservoirs on the same illuminated planar receiver.
			w, h := uint64(18), uint64(17)
			bank := uint64(s.r.frame.ReservoirBank)
			offset := ((3+4*(bank-1))*w*h + 4*(8*w+8)) * 4
			var record [16]byte
			if err := dev.(gfx.BufferReader).ReadBuffer(s.r.views[0].rtOut, offset, record[:]); err != nil {
				t.Fatal(err)
			}
			tag := binary.LittleEndian.Uint32(record[:])
			mass := (tag >> 10) & 63
			if tag>>16 != 16 || tag&1023 >= 16 || iteration == 0 && mass != 8 || iteration > 0 && mass <= 16 {
				t.Fatalf("iteration %d, reservoir header %x, mass %d", iteration, tag, mass)
			}
		}
	}
	p.Views[0].Lens.Cut = true
	for i := range p.Lights {
		p.Lights[i].Position[2] = 30
	}
	if got := draw(); got > 20 || s.r.frame.RayHistory != 0 {
		t.Fatal("history after cut", got)
	}

	// Each individual sample is pure red or green. On a camera cut the
	// spatial resolve alone must recover both channels of the mixed light.
	set(16)
	for i := range p.Lights {
		p.Lights[i].Color = mgl32.Vec3{1, 0, 0}
		if i%2 == 0 {
			p.Lights[i].Color = mgl32.Vec3{0, .3, 0}
		}
	}
	p.Frame++
	pic := s.draw()
	mixed := 0
	for y := 12; y <= 20; y++ {
		for x := 13; x <= 21; x++ {
			c := pic.NRGBAAt(x, y)
			if c.R > 25 && c.G > 15 {
				mixed++
			}
		}
	}
	if mixed < 60 || s.r.frame.RayHistory != 0 {
		t.Fatal("spatially resolved reflection", mixed, "of 81 pixels")
	}
}
