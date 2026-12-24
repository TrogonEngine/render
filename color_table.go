package render

import (
	"encoding/binary"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/core/contracts/gfx/ibl"
)

var _ gfx.ColorTables = (*Renderer)(nil)

const (
	// A larger cube is resampled to this side: past it the steps between
	// entries are finer than those of a 10-bit display.
	maxCubeSide = 129
	// maxCurve is the longest curve kept, a quarter of a step of 10 bits.
	maxCurve = 4096
	// maxTableEntries bounds all tables together, at 8 bytes each.
	maxTableEntries = 16 << 20
)

type colorTable struct {
	*gfx.ColorTable
	cube, curve uint32 // first entries
}

// colorTables holds every table in one buffer, so that a look can mix several
// with one binding.
type colorTables struct {
	list   map[gfx.ColorTableID]colorTable
	buffer gfx.BufferID
}

func (s *colorTables) free(r *Renderer) {
	r.Defer(s.buffer.Resource())
	s.buffer = 0
}

// SetColorTable implements [gfx.ColorTables]. Cubes with a side of more than
// 129 are resampled to that.
func (r *Renderer) SetColorTable(name string, t *gfx.ColorTable) error {
	if err := r.optionAllowed("colour tables"); err != nil {
		return err
	}
	id := gfx.ColorTableOf(name)
	if id == 0 {
		return errors.New("render: colour table without a name")
	}
	list := maps.Clone(r.look.tables.list)
	if t == nil {
		if _, ok := list[id]; !ok {
			return nil
		}
		delete(list, id)
	} else {
		if err := t.Validate(); err != nil {
			return fmt.Errorf("render: colour table %q: %w", name, err)
		}
		if t.Size > maxCubeSide {
			t = t.Resize(maxCubeSide)
		} else {
			c := *t
			c.Cube = slices.Clone(t.Cube)
			t = &c
		}
		if n := len(t.Curve); n > maxCurve {
			curve := make([]mgl32.Vec3, maxCurve)
			for i := range curve {
				at := float32(i) * float32(n-1) / (maxCurve - 1)
				k := min(int(at), n-2)
				curve[i] = t.Curve[k].Add(t.Curve[k+1].Sub(t.Curve[k]).Mul(at - float32(k)))
			}
			t.Curve = curve
		} else {
			t.Curve = slices.Clone(t.Curve)
		}
		if list == nil {
			list = map[gfx.ColorTableID]colorTable{}
		}
		list[id] = colorTable{ColorTable: t}
	}
	return r.uploadColorTables(list)
}

func (r *Renderer) uploadColorTables(list map[gfx.ColorTableID]colorTable) error {
	s := &r.look.tables
	n := 0
	for _, id := range slices.Sorted(maps.Keys(list)) {
		t := list[id]
		t.cube, t.curve = uint32(n), uint32(n+len(t.Cube))
		n += len(t.Cube) + len(t.Curve)
		list[id] = t
	}
	if n > maxTableEntries {
		return fmt.Errorf("render: colour tables need %d MB, the most is %d", n>>17, maxTableEntries>>17)
	}
	var buffer gfx.BufferID
	if n > 0 {
		data := make([]byte, 8*n)
		for _, t := range list {
			for first, colors := range map[uint32][]mgl32.Vec3{t.cube: t.Cube, t.curve: t.Curve} {
				for i, c := range colors {
					at := 8 * (int(first) + i)
					for k, x := range c {
						binary.LittleEndian.PutUint16(data[at+2*k:], ibl.F16(x))
					}
				}
			}
		}
		var err error
		if buffer, err = r.dev.CreateBuffer(&gfx.BufferDesc{Label: "camera.tables", Size: uint64(len(data)),
			Usage: gfx.BufferStorage | gfx.BufferCopyDst, Tag: gfx.MemTexture}); err != nil {
			return fmt.Errorf("render: colour tables: %w", err)
		}
		if err = r.dev.WriteBuffer(buffer, 0, data); err != nil {
			return errors.Join(fmt.Errorf("render: colour tables: %w", err), r.dev.Release(buffer.Resource()))
		}
	}
	r.Defer(s.buffer.Resource())
	s.list, s.buffer = list, buffer
	r.invalidate()
	return nil
}

// fill describes the tables of a look that the renderer has.
func (s *colorTables) fill(g *gpuCameraLook, mixes *gfx.TableMixes) {
	inverse := func(a, b mgl32.Vec3) mgl32.Vec4 {
		return mgl32.Vec4{1 / (b[0] - a[0]), 1 / (b[1] - a[1]), 1 / (b[2] - a[2])}
	}
	for _, m := range mixes {
		t, ok := s.list[m.Table]
		if !ok || m.Weight <= 0 {
			continue
		}
		k := g.Info[0]
		g.Info[0]++
		g.TableAt[k] = [4]uint32{t.cube, uint32(t.Size), t.curve, uint32(len(t.Curve))}
		g.TableMin[k] = t.Min.Vec4(m.Weight)
		if t.Size > 0 {
			g.TableScale[k] = inverse(t.Min, t.Max)
		}
		if len(t.Curve) > 0 {
			g.CurveMin[k], g.CurveScale[k] = t.CurveMin.Vec4(0), inverse(t.CurveMin, t.CurveMax)
		}
	}
}
