package scenerender

import (
	"testing"
	"time"
	"uuid"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/assets"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/core/contracts/world"
)

type clips struct {
	emptyRegistry
	blob     *assets.Blob
	status   assets.Status
	released int
}

func (c *clips) Status(assets.Handle) assets.Status { return c.status }
func (c *clips) Get(assets.Handle) (assets.Asset, bool) {
	return c.blob, c.status.State == assets.StateReady
}
func (c *clips) Release(assets.ScopeID, assets.Handle) error { c.released++; return nil }

// clouds is a renderer that holds volumes, by the density of their frame.
type clouds struct {
	uploads
	held map[gfx.VolumeID]float32
	next gfx.VolumeID
}

func (c *clouds) CreateVolume(d *gfx.VolumeData) (gfx.VolumeID, error) {
	c.next++
	c.held[c.next] = d.Density
	return c.next, nil
}
func (*clouds) UpdateVolume(gfx.VolumeID, *gfx.VolumeData) error { return nil }
func (c *clouds) DestroyVolume(id gfx.VolumeID) error            { delete(c.held, id); return nil }

// countingClip is a clip of ten frames a second, of density 1, 2 and so on.
func countingClip(t *testing.T, frames int) *assets.Blob {
	t.Helper()
	i := 0
	data, err := gfx.EncodeVolumeClip(10, 8, func() (*gfx.VolumeData, error) {
		if i == frames {
			return nil, nil
		}
		i++
		return gfx.NewVolumeData("", [3]uint32{1, 1, 1}, mgl32.Vec3{}, mgl32.Vec3{1, 1, 1}, func(_ [3]uint32, p *[gfx.VolumeBrickPoints]gfx.VolumePoint) bool {
			p[364].Density = float32(i)
			return true
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	return &assets.Blob{Data: data}
}

func TestVolumeComponent(t *testing.T) {
	p, _, s := portalScene(t)
	d := &clouds{held: map[gfx.VolumeID]float32{}}
	reg := &clips{blob: countingClip(t, 5), status: assets.Status{State: assets.StatePending}}
	p.r, p.reg = d, reg
	v := gfx.DefaultSceneVolume()
	v.Volume, v.Kelvin, v.Density = uuid.UUID{9}, 1800, 3
	one := s.at(mgl32.Vec3{1, 2, 3}, gfx.SceneVolumeComponentID, &v)
	out := &gfx.FramePacket{}
	draw := func(step time.Duration) float32 {
		t.Helper()
		out.Reset()
		p.filmStep = step
		// emit takes the step from its context, so visit as emit does.
		p.packet, p.store, p.pending = out, s, 0
		p.volumes, p.global = world.Read[gfx.SceneVolume](nil, s), world.Read[world.GlobalTransform](nil, s)
		s.Each(p.withVolume, p.visitVolume)
		p.extracted++
		p.sweepVolumes()
		if len(out.Volumes) == 0 {
			return 0
		}
		return d.held[out.Volumes[0].Volume]
	}
	if draw(0) != 0 || p.pending != 1 {
		t.Fatal("drew an asset that is loading", p.pending)
	}
	reg.status = assets.Status{State: assets.StateReady, Revision: 1}
	if got := draw(0); got != 1 || p.pending != 0 {
		t.Fatal("the first frame", got, p.pending)
	}
	if q := out.Volumes[0]; q.Transform.Col(3) != (mgl32.Vec4{1, 2, 3, 1}) || q.Kelvin != 1800 || q.Density != 3 || q.Albedo != v.Albedo {
		t.Fatalf("%+v", q)
	}
	var got []float32
	for range 6 {
		got = append(got, draw(100*time.Millisecond))
	}
	for i, want := range []float32{2, 3, 4, 5, 1, 2} {
		if got[i] != want {
			t.Fatal("a loop", got)
		}
	}
	if len(d.held) > 5 || len(d.held) < 2 {
		t.Fatal("holds", d.held)
	}
	v.Speed = 2
	if got := draw(100 * time.Millisecond); got != 4 {
		t.Fatal("twice as fast", got)
	}
	v.Playing = false
	if got := draw(time.Second); got != 4 {
		t.Fatal("paused", got)
	}
	v.Playing, v.Loop, v.Speed, v.Start = true, false, 1, .3
	if a, b := draw(0), draw(5*time.Second); a != 4 || b != 5 {
		t.Fatal("a jump and the end", a, b)
	}
	// The same clip in another place shares the frame.
	w := v
	s.at(mgl32.Vec3{4, 0, 0}, gfx.SceneVolumeComponentID, &w)
	w.Start = .4
	for range 5 {
		draw(0)
	}
	if len(out.Volumes) != 2 || out.Volumes[0].Volume != out.Volumes[1].Volume || len(d.held) != 1 {
		t.Fatal(out.Volumes, d.held)
	}
	// A new bake of the file replaces it.
	reg.blob, reg.status.Revision = countingClip(t, 2), 2
	if got := draw(0); got != 2 {
		t.Fatal("after a reload", got)
	}
	v.Volume, w.Volume = uuid.UUID{}, uuid.UUID{}
	for range 5 {
		draw(0)
	}
	if len(d.held) != 0 || reg.released != 1 || len(p.clips) != 0 || len(p.clipPlayers) != 0 {
		t.Fatal("left", d.held, reg.released)
	}
	_ = one
	// Damage is reported once and draws nothing.
	v.Volume, reg.blob = uuid.UUID{8}, &assets.Blob{Data: []byte("nothing")}
	if draw(0) != 0 || draw(0) != 0 || p.pending != 0 {
		t.Fatal("drew a damaged clip")
	}
}
