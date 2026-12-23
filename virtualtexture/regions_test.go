package virtualtexture

import (
	"bytes"
	"errors"
	"image"
	"math/rand/v2"
	"testing"

	"github.com/trogonengine/core/contracts/gfx"
)

func TestSparseRegions(t *testing.T) {
	c := fixture(t)
	a, b, d := image.Rect(0, 0, 3, 3), image.Rect(28, 28, 32, 32), image.Rect(12, 12, 15, 15)
	s, err := c.UpdateRegions([]image.Rectangle{b, a, a, image.Rect(2, 1, 4, 3)}, 0, 1)
	if err != nil || s != (Stats{Loaded: 1, Resident: 2, Pending: 1}) || lookup(c, 0, 0) != (Page{}) {
		t.Fatal("overlap or order", s, err)
	}
	s, err = c.UpdateRegions([]image.Rectangle{a, b, d}, 0, 3)
	if err != nil || s != (Stats{Loaded: 2, Resident: 4}) || lookup(c, 7, 7) != (Page{7, 7, 0}) || lookup(c, 5, 5).Mip != c.root {
		t.Fatal("gap requested", s, err)
	}
	// Touch the middle page, then protect both corners before evicting.
	if _, err := c.Update(d, 0, 0); err != nil {
		t.Fatal(err)
	}
	s, err = c.UpdateRegions([]image.Rectangle{image.Rect(16, 16, 20, 20), b, a}, 0, 1)
	if err != nil || s != (Stats{Loaded: 1, Evicted: 1, Resident: 4}) || lookup(c, 3, 3).Mip != c.root || lookup(c, 0, 0).Mip != 0 || lookup(c, 7, 7).Mip != 0 {
		t.Fatal("lost visible tiles", s, err)
	}
	revision := c.revision
	for _, bad := range [][]image.Rectangle{nil, {a, {}}, {b, image.Rect(-1, 0, 2, 2)}} {
		if _, err := c.UpdateRegions(bad, 0, 2); err == nil || c.revision != revision {
			t.Fatal("invalid request", bad, err)
		}
	}
	// Four distinct fine pages become two at mip one.
	s, err = c.UpdateRegions([]image.Rectangle{image.Rect(0, 0, 8, 4), image.Rect(24, 28, 32, 32)}, 0, 2)
	if err != nil || s.Mip != 1 || s.Loaded != 2 || s.Pending != 0 {
		t.Fatal("coarsening", s, err)
	}
}

// Compare incremental edits with an independent lookup at every cell.
// This exercises eviction of a parent whose children are still resident,
// hiding and revealing cached levels, and partially served requests.
func TestPageTableMatchesAncestors(t *testing.T) {
	rng := rand.New(rand.NewPCG(45, 71))
	c, err := New(Config{Tile: 1, Pages: 32, Side: 4, Read: func(Page, *image.NRGBA) error { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	for step := range 500 {
		var visible []image.Rectangle
		for range 1 + rng.IntN(7) {
			x, y := rng.IntN(32), rng.IntN(32)
			visible = append(visible, image.Rect(x, y, min(32, x+1+rng.IntN(4)), min(32, y+1+rng.IntN(4))))
		}
		s, err := c.UpdateRegions(visible, rng.IntN(6), rng.IntN(6))
		if err != nil {
			t.Fatal(err)
		}
		for y := range 32 {
			for x := range 32 {
				want := [4]byte{0, 0, byte(c.root), 255}
				for mip := s.Mip; mip < c.root; mip++ {
					if e := c.live[Page{x >> mip, y >> mip, mip}]; e != nil {
						i := e.Value.(slot).index
						want = [4]byte{byte(i % c.cfg.Side), byte(i / c.cfg.Side), byte(mip), 255}
						break
					}
				}
				got := [4]byte(c.table.Mips[0][4*(32*y+x):])
				if got != want {
					t.Fatalf("step %d mip %d cell %d,%d got %v want %v", step, s.Mip, x, y, got, want)
				}
			}
		}
	}
}

type tableRecorder struct {
	gfx.Device
	data                              []byte
	width                             int
	patches, full, bytes, atlas, fail int
}

func (d *tableRecorder) WriteTextureRegion(id gfx.TextureID, x, y, w, h uint32, data []byte) error {
	if id == 1 {
		d.atlas++
		return nil
	}
	d.patches++
	if d.patches == d.fail {
		return errors.New("table unavailable")
	}
	if int(w*h)*4 != len(data) {
		return errors.New("incorrect table stride")
	}
	for i := range int(h) {
		off := 4 * ((int(y)+i)*d.width + int(x))
		copy(d.data[off:off+int(w)*4], data[i*int(w)*4:])
	}
	d.bytes += len(data)
	return nil
}

func (d *tableRecorder) WriteTexture(id gfx.TextureID, mip, layer uint32, data []byte) error {
	if id != 2 || len(data) != len(d.data) {
		return errors.New("unexpected texture")
	}
	d.full++
	copy(d.data, data)
	d.bytes += len(data)
	return nil
}

func TestTablePublishRetryAndLag(t *testing.T) {
	c := fixture(t)
	bind := func() (*Binding, *tableRecorder) {
		d := &tableRecorder{data: bytes.Clone(c.table.Mips[0]), width: c.cfg.Pages}
		return &Binding{cache: c, renderer: &tileRenderer{dev: d}, atlas: 1, table: 2, revision: c.revision, atlasRevision: c.atlasRevision}, d
	}
	b, d := bind()
	other, late := bind()
	syncTable := func(b *Binding, d *tableRecorder) {
		t.Helper()
		if err := b.Sync(); err != nil || !bytes.Equal(d.data, c.table.Mips[0]) {
			t.Fatal("stale table", err)
		}
	}
	if _, err := c.UpdateRegions([]image.Rectangle{image.Rect(0, 0, 8, 4), image.Rect(28, 28, 32, 32)}, 0, 3); err != nil {
		t.Fatal(err)
	}
	d.fail = 2
	if err := b.Sync(); err == nil || d.bytes != 8 || d.atlas != 3 || b.revision == c.revision {
		t.Fatal("expected one merged span then failure", err, d)
	}
	if _, err := c.Update(image.Rect(12, 12, 16, 16), 0, 1); err != nil {
		t.Fatal(err)
	}
	syncTable(b, d)
	syncTable(b, d)
	if d.full != 0 || d.atlas != 4 || d.bytes != 24 {
		t.Fatal("retry resent atlas or full table", d)
	}
	for i := range 80 {
		x, y := 4*(i%8), 4*((i/8)%8)
		if _, err := c.Update(image.Rect(x, y, x+1, y+1), 0, 1); err != nil {
			t.Fatal(err)
		}
		syncTable(b, d)
	}
	syncTable(other, late)
	if d.full != 0 || late.full != 1 || late.patches != 0 {
		t.Fatal("history recovery", d.full, late.full, late.patches)
	}
	if _, err := c.Update(image.Rect(8, 8, 16, 16), 1, 1); err != nil {
		t.Fatal(err)
	}
	syncTable(b, d)
	syncTable(other, late)
}
