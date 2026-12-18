package wgpu

import (
	"bytes"
	"errors"
	"log/slog"
	"runtime"
	"strings"
	"testing"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/internal/gpulimits"
)

// TestOpenFallsBackToSoftware: with no backend chosen, a primary backend
// that has no adapter here (a VM, a machine without drivers) falls back to
// the software driver, and the device says why; NoFallback reports the
// failure instead (§15.12). The plugin logs the adapter and driver.
func TestOpenFallsBackToSoftware(t *testing.T) {
	missing := gfx.BackendMetal // no adapter off macOS
	if runtime.GOOS == "darwin" {
		missing = gfx.BackendDX12
	}
	if _, err := open(Config{Backend: missing}); !errors.Is(err, gfx.ErrNoAdapter) {
		t.Skipf("%s opens here (%v): it cannot stand in for a missing primary backend", missing, err)
	}
	if _, err := open(Config{Backend: gfx.BackendSoftware}); errors.Is(err, gfx.ErrNoAdapter) {
		t.Skipf("no software adapter: %v", err)
	}

	d, err := openChain(Config{}, missing)
	if err != nil {
		t.Fatalf("no fallback: %v", err)
	}
	defer d.Close()
	if c := d.Caps(); c.Backend != gfx.BackendSoftware {
		t.Fatalf("fell back to %s, want software", c.Backend)
	}
	if !errors.Is(d.FellBack(), gfx.ErrNoAdapter) {
		t.Fatalf("FellBack() = %v, want the primary backend's no-adapter error", d.FellBack())
	}
	var buf bytes.Buffer
	(&Plugin{Config: Config{Logger: slog.New(slog.NewTextHandler(&buf, nil))}}).report(d)
	if out := buf.String(); !strings.Contains(out, "level=WARN") || !strings.Contains(out, "software driver") ||
		!strings.Contains(out, "driver=") || !strings.Contains(out, "reason=") {
		t.Errorf("the fallback was logged as %q", out)
	}

	if _, err := openChain(Config{NoFallback: true}, missing); !errors.Is(err, gfx.ErrNoAdapter) {
		t.Fatalf("NoFallback opened a device or failed otherwise: %v", err)
	}
	// A backend chosen in Config is never swapped for another.
	if _, err := Open(Config{Backend: missing}); !errors.Is(err, gfx.ErrNoAdapter) {
		t.Fatalf("Open with %s: %v, want no adapter", missing, err)
	}
}

// TestBlockedDriverFallsBack: an adapter whose driver is on the blocklist
// counts as missing, so Open falls back to the software driver and says
// why; IgnoreBlocklist opens it anyway (§15.12).
func TestBlockedDriverFallsBack(t *testing.T) {
	primary := PrimaryBackend()
	probe, err := open(Config{Backend: primary})
	if err != nil {
		t.Skipf("no %s adapter here: %v", primary, err)
	}
	c := probe.Caps()
	probe.Close()
	if c.DeviceType == gfx.DeviceCPU {
		t.Skipf("the %s adapter is a software one (%s)", primary, c.Adapter)
	}
	sw, err := open(Config{Backend: gfx.BackendSoftware})
	if err != nil {
		t.Skipf("no software adapter: %v", err)
	}
	sw.Close()
	rules := []gfx.DriverRule{{Backend: primary, Adapter: c.Adapter, Reason: "test rule"}}

	d, err := openChain(Config{Blocklist: rules}, primary)
	if err != nil {
		t.Fatalf("no fallback from a blocked driver: %v", err)
	}
	defer d.Close()
	if got := d.Caps().Backend; got != gfx.BackendSoftware {
		t.Fatalf("opened %s, want software", got)
	}
	if !errors.Is(d.FellBack(), gfx.ErrBlocked) || !strings.Contains(d.FellBack().Error(), "test rule") {
		t.Fatalf("FellBack() = %v, want the blocklist rule", d.FellBack())
	}
	if _, err := openChain(Config{Blocklist: rules, NoFallback: true}, primary); !errors.Is(err, gfx.ErrBlocked) {
		t.Fatalf("NoFallback: %v, want ErrBlocked", err)
	}
	ok, err := openChain(Config{Blocklist: rules, IgnoreBlocklist: true}, primary)
	if err != nil {
		t.Fatalf("IgnoreBlocklist: %v", err)
	}
	defer ok.Close()
	if got := ok.Caps().Backend; got != primary {
		t.Fatalf("IgnoreBlocklist opened %s, want %s", got, primary)
	}
}

func TestGrantedLimitsFallback(t *testing.T) {
	limits := gfx.BaselineLimits()
	limits.MaxStorageBuffersPerShaderStage--
	reason := gpulimits.CheckBaseline("limited GPU", limits)
	if !errors.Is(reason, gfx.ErrUnsupported) {
		t.Fatal(reason)
	}
	for _, cfg := range []Config{{Backend: gfx.BackendVulkan, NoFallback: true}, {Backend: gfx.BackendSoftware}} {
		if d, err := softwareFallback(cfg, reason); d != nil || err != reason {
			t.Fatalf("unexpected retry for %+v: %v", cfg, err)
		}
	}
	cfg := Config{Backend: gfx.BackendVulkan}
	if d, err := softwareFallback(cfg, gfx.ErrDeviceLost); d != nil || err != gfx.ErrDeviceLost {
		t.Fatal("masked unrelated error", err)
	}
	d, err := softwareFallback(cfg, reason)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if d.Caps().Backend != gfx.BackendSoftware || d.FellBack() != reason {
		t.Fatal("missing fallback reason", d.FellBack())
	}
}
