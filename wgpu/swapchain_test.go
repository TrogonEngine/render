package wgpu

import (
	"errors"
	"testing"

	"github.com/trogonengine/core/contracts/gfx"
	gw "github.com/trogonengine/gpu"
)

type testWindowQueue struct {
	suppressed, during bool
	err                error
}

func (q *testWindowQueue) SetSwapchainSuppressed(s bool) { q.suppressed = s }
func (q *testWindowQueue) Submit(...*gw.CommandBuffer) (uint64, error) {
	q.during = q.suppressed
	return 37, q.err
}

func TestOffscreenSubmission(t *testing.T) {
	for _, fail := range []error{nil, errors.New("device lost")} {
		q := &testWindowQueue{err: fail}
		idx, err := submitOffscreen(q, nil)
		if err != fail || idx != 37 || !q.during || q.suppressed {
			t.Fatal(idx, err, q)
		}
	}
	d := &Device{}
	if d.usesSurface(gfx.ColorAttachment{}) {
		t.Fatal("a depth-only pass has no window")
	}
	d.surfTex = 42
	if d.usesSurface(gfx.ColorAttachment{Target: 17}) ||
		!d.usesSurface(gfx.ColorAttachment{Target: 42}) ||
		!d.usesSurface(gfx.ColorAttachment{Target: 17, Resolve: 42}) {
		t.Fatal("wrong window attachment")
	}
}
