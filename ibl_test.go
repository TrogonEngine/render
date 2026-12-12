package render

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/core/contracts/gfx/ibl"
	"github.com/trogonengine/render/null"
)

func bakedSky(size uint32, base float32) *ibl.Map {
	texels := func(n uint32, v float32) []byte {
		data := make([]byte, n*n*8)
		ibl.PutF16(data, v)
		return data
	}
	m := &ibl.Map{Size: size, Specular: make([][6][]byte, ibl.Mips(size)), BRDF: texels(ibl.BRDFSize, base)}
	for i := range m.Specular {
		for f := range m.Specular[i] {
			m.Specular[i][f] = texels(size>>i, base+float32(6*i+f))
		}
	}
	for f := range m.Irradiance {
		m.Irradiance[f] = texels(ibl.IrradianceSize, base+float32(f))
	}
	return m
}

type iblWrite struct {
	id        gfx.TextureID
	mip, face uint32
	data      []byte
}

type iblDevice struct {
	*null.Device
	writes     []iblWrite
	failWrite  int
	failSubmit bool
	rebuilds   int
}

var errIBL = errors.New("injected environment failure")

func (d *iblDevice) WriteTexture(id gfx.TextureID, mip, face uint32, data []byte) error {
	switch d.Label(id.Resource()) {
	case "brdf", "env.specular", "env.irradiance":
		if d.failWrite == len(d.writes)+1 {
			return errIBL
		}
		d.writes = append(d.writes, iblWrite{id, mip, face, bytes.Clone(data)})
	}
	return d.Device.WriteTexture(id, mip, face, data)
}

func (d *iblDevice) Submit(l *gfx.CommandList) (gfx.SubmissionIndex, error) {
	if d.failSubmit {
		return 0, errIBL
	}
	return d.Device.Submit(l)
}
func (d *iblDevice) Rebuild() error { d.rebuilds++; return nil }

func iblRenderer(t *testing.T, size uint32) (*Renderer, *iblDevice) {
	t.Helper()
	d := &iblDevice{Device: null.New(null.Config{})}
	r, err := New(d, Config{Logger: quietLogger(), ProbeSize: size, NoBackgroundPrewarm: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeAll(t, r, d.Device) })
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	d.writes = nil
	return r, d
}

func (d *iblDevice) checkMap(t *testing.T, r *Renderer, m *ibl.Map) {
	t.Helper()
	if len(d.writes) != len(m.Specular)*6+7 {
		t.Fatal("upload count", len(d.writes))
	}
	next := 0
	check := func(id gfx.TextureID, mip, face int, data []byte) {
		t.Helper()
		w := d.writes[next]
		next++
		if w.id != id || w.mip != uint32(mip) || w.face != uint32(face) || !bytes.Equal(data, w.data) {
			t.Fatalf("wrong texture, subresource or texels at write %d", next)
		}
	}
	for i := range m.Specular {
		for f, data := range m.Specular[i] {
			check(r.shared.envSpec, i, f, data)
		}
	}
	for f, data := range m.Irradiance {
		check(r.shared.envIrr, 0, f, data)
	}
	check(r.shared.brdf, 0, 0, m.BRDF)
	d.writes = d.writes[:0]
}

func TestIBLUpload(t *testing.T) {
	for _, size := range []uint32{8, 16, 64, 256} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			r, d := iblRenderer(t, size)
			if r.EnvironmentSize() != size {
				t.Fatal("wrong environment size", r.EnvironmentSize())
			}
			p := packet(nil, 0)
			m := bakedSky(size, 2)
			p.Environment.IBL = m
			draw := func() {
				if err := r.Render(p); err != nil {
					t.Fatal(err)
				}
			}
			draw()
			d.checkMap(t, r, m)
			if r.Stats().ProbeCaptures != 0 || r.frame.Env[2] != float32(len(m.Specular)-1) {
				t.Fatal("procedural capture or wrong roughness chain")
			}
			// The asset supplies a background even with an empty procedural sky.
			draws := d.Stats().Draws
			draw()
			withBackground := d.Stats().Draws - draws
			p.Environment.Sky.Zenith[0] = 12
			p.Sun.Ambient = .5
			draw()
			if n := testing.AllocsPerRun(10, draw); n != 0 {
				t.Fatal("cached frame allocations", n)
			}
			if len(d.writes) != 0 || r.Stats().ProbeCaptures != 0 {
				t.Fatal("repeated immutable map upload or sky capture")
			}
			p.Environment.IBL = bakedSky(size, 70)
			draw()
			d.checkMap(t, r, p.Environment.IBL)
			p.Environment.IBL = nil
			p.Environment.Sky = gfx.Sky{}
			draw()
			if len(d.writes) != 1 || d.writes[0].id != r.shared.brdf || !bytes.Equal(d.writes[0].data, ibl.BRDFTable(ibl.BRDFSize)) || r.Stats().ProbeCaptures != 1 {
				t.Fatal("procedural lighting or LUT not restored")
			}
			draws = d.Stats().Draws
			draw()
			if d.Stats().Draws-draws+1 != withBackground {
				t.Fatal("missing baked background or unexpected procedural background")
			}
		})
	}
}

func TestIBLProbeRefresh(t *testing.T) {
	r, d := iblRenderer(t, 16)
	p := packet(nil, 0)
	for range 2 {
		id, err := r.CreateProbe("room")
		if err != nil {
			t.Fatal(err)
		}
		p.Probes = append(p.Probes, gfx.ProbePlacement{Probe: id, BoxMin: mgl32.Vec3{-1, -1, -1}, BoxMax: mgl32.Vec3{1, 1, 1}})
	}
	check := func(pending int, captures uint64) {
		t.Helper()
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
		if s := r.Settled(0); s.PendingProbes != pending || s.Settled != (pending == 0) || r.Stats().ProbeCaptures != captures {
			t.Fatal(s, r.Stats().ProbeCaptures)
		}
		if (r.frame.Probes[1].BoxMinLayer[3] == 0) != (pending != 0) {
			t.Fatal("stale probe used during transition")
		}
	}
	check(1, 2)
	check(0, 3)
	p.Environment.IBL = bakedSky(16, 1)
	check(1, 4)
	d.checkMap(t, r, p.Environment.IBL)
	check(0, 5)
	check(0, 5)
	p.Environment.IBL = bakedSky(16, 4)
	check(1, 6)
	check(0, 7)
	d.checkMap(t, r, p.Environment.IBL)
	// A failed refresh must leave the other probe and the uploaded map
	// intact. Only commands discarded with this submission need retrying.
	if err := r.CaptureProbe(p.Probes[1].Probe); err != nil {
		t.Fatal(err)
	}
	d.failSubmit = true
	if err := r.Render(p); !errors.Is(err, errIBL) {
		t.Fatal(err)
	}
	if s := r.Settled(0); s.PendingProbes != 1 || s.Settled {
		t.Fatal(s)
	}
	d.failSubmit = false
	check(0, 8)
	if len(d.writes) != 0 {
		t.Fatal("probe failure evicted uploaded IBL")
	}
	p.Environment.IBL = nil
	check(1, 10)
	check(0, 11)
}

func TestIBLValidation(t *testing.T) {
	r, d := iblRenderer(t, 16)
	p := packet(nil, 0)
	good := bakedSky(16, 1)
	p.Environment.IBL = good
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	d.checkMap(t, r, good)
	wrong := bakedSky(16, 2)
	wrong.Specular[1][2] = nil
	invalid := bakedSky(16, 2)
	ibl.PutF16(invalid.BRDF, float32(math.Inf(1)))
	for _, m := range []*ibl.Map{bakedSky(8, 2), wrong, invalid} {
		p.Environment.IBL = m
		if err := r.Render(p); err == nil {
			t.Fatal("accepted invalid map")
		}
		p.Environment.IBL = good
		if err := r.Render(p); err != nil || len(d.writes) != 0 {
			t.Fatal("invalid map affected current environment", err)
		}
	}
}

func TestIBLFailure(t *testing.T) {
	r, d := iblRenderer(t, 16)
	p := packet(nil, 0)
	a, b := bakedSky(16, 1), bakedSky(16, 2)
	draw := func(m *ibl.Map, want error) {
		t.Helper()
		p.Environment.IBL = m
		if err := r.Render(p); !errors.Is(err, want) {
			t.Fatalf("got %v, want %v", err, want)
		}
	}
	draw(a, nil)
	d.checkMap(t, r, a)
	for _, write := range []int{2, 6*len(a.Specular) + 4, 6*len(a.Specular) + 7} {
		d.failWrite = write
		draw(b, errIBL)
		if r.Settled(0).Settled {
			t.Fatal("partial upload reported settled")
		}
		d.writes = nil
		d.failWrite = 0
		draw(a, nil)
		d.checkMap(t, r, a)
	}
	d.failWrite = 1
	draw(nil, errIBL)
	d.failWrite = 0
	draw(a, nil)
	d.checkMap(t, r, a)
	d.failSubmit = true
	draw(nil, errIBL)
	if r.Settled(0).Settled || r.Stats().ProbeCaptures != 0 {
		t.Fatal("unsubmitted sky reported ready")
	}
	d.failSubmit = false
	draw(nil, nil)
	if r.Stats().ProbeCaptures != 1 || !r.Settled(0).Settled {
		t.Fatal("failed to restore procedural sky")
	}
}

func TestIBLDeviceRecovery(t *testing.T) {
	d := &iblDevice{Device: null.New(null.Config{})}
	rp := NewPlugin(Config{Logger: quietLogger(), ProbeSize: 16, NoBackgroundPrewarm: true})
	app := core.NewApp(&devicePlugin{dev: d}, rp)
	if err := app.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := app.Shutdown(); err != nil {
			t.Error(err)
		}
		if err := d.Close(); err != nil {
			t.Error(err)
		}
	}()
	m := bakedSky(16, 3)
	frame := func() {
		app.MustResource[*gfx.Packets]().Back().Environment.IBL = m
		if err := app.Frame(time.Second / 60); err != nil {
			t.Fatal(err)
		}
		if err := rp.Err(); err != nil {
			t.Fatal(err)
		}
		if len(d.writes) == 0 || d.writes[0].id != rp.Renderer().shared.brdf {
			t.Fatal("missing initial LUT")
		}
		d.writes = d.writes[1:]
		d.checkMap(t, rp.Renderer(), m)
	}
	frame()
	first := rp.Renderer()
	rp.DeviceLost()
	frame()
	if first == rp.Renderer() || d.rebuilds != 1 {
		t.Fatal("device not rebuilt")
	}
}
