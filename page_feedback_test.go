package render

import (
	"encoding/binary"
	"errors"
	"math"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

// Delay completion by a tick to exercise the asynchronous request protocol.
// Shader results are checked separately in geometrypages and scenerender.
type pageRecorder struct {
	*computeRecorder
	requests int
}

func (d *pageRecorder) SubmitFeedback(cmd *gfx.CommandList, output gfx.BufferID, size uint64) (gfx.SubmissionIndex, func([]byte) (bool, error), error) {
	if size != 4 || d.Bytes(output.Resource()) != size {
		return 0, nil, errors.New("expected one page")
	}
	d.requests++
	idx, err := d.Submit(cmd)
	pending := true
	return idx, func(dst []byte) (bool, error) {
		if dst == nil {
			return true, nil
		}
		if pending {
			pending = false
			return false, nil
		}
		binary.LittleEndian.PutUint32(dst, math.Float32bits(42))
		return true, nil
	}, err
}

func TestDesktopPageFeedback(t *testing.T) {
	for _, backend := range []gfx.Backend{gfx.BackendVulkan, gfx.BackendDX12, gfx.BackendMetal, gfx.BackendSoftware, gfx.BackendGLES} {
		t.Run(string(backend), func(t *testing.T) {
			dev := &pageRecorder{computeRecorder: &computeRecorder{Device: null.New(null.Config{}), backend: backend, dispatches: make(map[string]int)}}
			r, err := New(dev, Config{DisableRayTracing: true, NoBackgroundPrewarm: true, ShadowSize: 64, ProbeSize: 16, Logger: quietLogger()})
			if err != nil {
				t.Fatal(err)
			}
			defer closeAll(t, r, dev.Device)
			if err := r.PrewarmBuiltins(); err != nil {
				t.Fatal(err)
			}
			pages := []PageBound{{Radius: 1, Error: 1}}
			f, err := r.NewPageFeedback(pages)
			if backend == gfx.BackendSoftware || backend == gfx.BackendGLES {
				if !errors.Is(err, gfx.ErrUnsupported) {
					t.Fatal("expected CPU projection", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if r.cull.cull != 0 || r.cull.hzb == 0 {
				t.Fatal("expected only the depth pyramid")
			}
			p := packet(nil, 0)
			p.Views = append(p.Views, p.Views[0])
			p.Revision = 1
			if err := r.Render(p); err != nil {
				t.Fatal(err)
			}
			models := []PageModel{{Transform: mgl32.Ident4()}}
			dst := []float32{-1}
			poll := func(wantFresh, wantPending bool, want float32) {
				t.Helper()
				fresh, err := f.Poll(dst, models)
				if err != nil || fresh != wantFresh || f.Pending() != wantPending || dst[0] != want {
					t.Fatal(err, fresh, f.Pending(), dst)
				}
			}
			poll(false, true, -1)
			poll(false, true, -1)
			poll(true, false, 42)
			if dev.dispatches[hzbShader+".cs_hzb"] != 12 || dev.dispatches["geometry.feedback.cs_first"] != 1 || dev.dispatches["geometry.feedback.cs_merge"] != 1 {
				t.Fatal("expected two 64x32 pyramids and both views", dev.dispatches)
			}
			if err := r.Render(p); err != nil {
				t.Fatal(err)
			}
			poll(false, false, 42)
			if dev.requests != 1 {
				t.Fatal("unchanged scene resubmitted")
			}
			p.Views[0].View = mgl32.Translate3D(0, 0, -2)
			if err := r.Render(p); err != nil {
				t.Fatal(err)
			}
			r.limits.MaxComputeWorkgroupsPerDimension = 1
			if _, err := f.Poll(dst, models); !errors.Is(err, gfx.ErrUnsupported) || f.Pending() || dev.requests != 1 {
				t.Fatal("oversized depth dispatch", err, dev.requests)
			}
		})
	}
}
