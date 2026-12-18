package render

import (
	"testing"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

func TestPrewarmFrame(t *testing.T) {
	r, dev := newRenderer(t, null.Config{Lag: 4}, Config{})
	defer closeAll(t, r, dev)
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	p := packet(nil, 0)
	p.Views[0].Target = gfx.TargetSurface
	if r.PrewarmFrame(p) == nil || r.last != 0 {
		t.Fatal("accepted a visible warmup")
	}
	p.Views[0].Target = gfx.TargetOffscreen
	if err := r.PrewarmFrame(p); err != nil {
		t.Fatal(err)
	}
	if r.last == 0 || dev.Completed() < r.last {
		t.Fatal("returned before GPU completion")
	}
}
