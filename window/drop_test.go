package window

import (
	"slices"
	"testing"

	gogpu "github.com/trogonengine/platform"
)

func TestFileDrops(t *testing.T) {
	p := &Plugin{gp: gogpu.NewApp(gogpu.DefaultConfig())}
	p.bindDrops()
	if got := p.TakeFileDrops(); got != nil {
		t.Fatalf("drops before any: %v", got)
	}
	paths := []string{"/a/tree.png", "/a/rock.gltf"}
	p.drops.enter(paths, 10, 20)
	paths[0] = "changed"
	if d, ok := p.FileDrag(); !ok || d.X != 10 || d.Y != 20 || d.Paths[0] != "/a/tree.png" {
		t.Fatalf("drag after enter = %+v, %v", d, ok)
	}
	p.drops.move(30, 40)
	if d, _ := p.FileDrag(); d.X != 30 || d.Y != 40 {
		t.Fatalf("drag after move = %+v", d)
	}
	p.drops.leave()
	if _, ok := p.FileDrag(); ok {
		t.Fatal("drag still over after leave")
	}
	p.drops.move(1, 1) // a stray move after leave starts nothing
	if _, ok := p.FileDrag(); ok {
		t.Fatal("move after leave started a drag")
	}

	p.drops.enter(nil, 0, 0) // Windows: no paths before the drop
	p.drops.drop([]string{"/b/song.ogg"}, 5, 6)
	p.drops.drop(nil, 0, 0) // nothing dropped
	if _, ok := p.FileDrag(); ok {
		t.Fatal("drag still over after drop")
	}
	got := p.TakeFileDrops()
	if len(got) != 1 || !slices.Equal(got[0].Paths, []string{"/b/song.ogg"}) || got[0].X != 5 || got[0].Y != 6 {
		t.Fatalf("drops = %+v", got)
	}
	if p.TakeFileDrops() != nil {
		t.Fatal("drops not cleared by take")
	}
}

func TestFileDropsKeepNewest(t *testing.T) {
	var d fileDrops
	for i := range maxDrops + 3 {
		d.drop([]string{string(rune('a' + i%26))}, float64(i), 0)
	}
	got := d.take()
	if len(got) != maxDrops || got[0].X != 3 || got[maxDrops-1].X != maxDrops+2 {
		t.Fatalf("kept %d drops, first x %v", len(got), got[0].X)
	}
}
