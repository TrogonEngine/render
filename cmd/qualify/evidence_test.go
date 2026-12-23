package main

import (
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fixturePNG(t *testing.T, dir, name string, width, height int, value byte) {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, width, height))
	img.SetNRGBA(0, 0, color.NRGBA{R: value, A: 255})
	f, err := os.Create(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

// Build synthetic output for the parser only. These fixtures never select
// a driver and must not be confused with a platform run.
func evidenceFixture(t *testing.T, host string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	backend := nativeBackends[host]
	arch := "amd64"
	if host == "darwin" {
		arch = "arm64"
	}
	var log strings.Builder
	fmt.Fprintln(&log, host, arch, "go1.27.1", backend, "test-revision")
	for _, s := range nativeSuites(backend) {
		fmt.Fprintln(&log, "=== SUITE", s.binary)
		fmt.Fprintf(&log, "backend=%s type=integrated-gpu adapter=%q driver=%q clamped=0\n", strings.ToLower(backend), "Fixture GPU", "test driver")
		for _, group := range [][]string{s.tests, s.subtests} {
			for _, name := range group {
				fmt.Fprintln(&log, "--- PASS:", name, "(0.01s)")
			}
		}
		fmt.Fprintln(&log, "PASS")
	}
	fixturePNG(t, dir, "wgsl.png", 64, 32, 255)
	fixturePNG(t, dir, "spirv.png", 64, 32, 255)
	for i, name := range []string{"left", "right", "blocked"} {
		fixturePNG(t, dir, "room-"+name+".png", 512, 384, byte(i))
	}
	summary, err := captureSummary(dir)
	if err != nil {
		t.Fatal(err)
	}
	return dir, log.String() + summary + "Qualification passed\n"
}

func TestVerifyEvidence(t *testing.T) {
	for _, host := range []string{"windows", "darwin", "linux"} {
		t.Run(host, func(t *testing.T) {
			dir, log := evidenceFixture(t, host)
			write := func(body string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(dir, "qualify.log"), []byte(body), 0600); err != nil {
					t.Fatal(err)
				}
			}
			write(log)
			if _, err := verifyEvidence(dir, host, "test-revision"); err != nil {
				t.Fatal(err)
			}
			other := "windows"
			if host == other {
				other = "darwin"
			}
			if _, err := verifyEvidence(dir, other, "test-revision"); err == nil {
				t.Fatal("accepted different platform")
			}
			if _, err := verifyEvidence(dir, host, "stale"); err == nil {
				t.Fatal("accepted different revision")
			}
			for name, bad := range map[string]string{
				"wrong adapter": strings.Replace(log, "Fixture GPU", "Another GPU", 1),
				"software":      strings.ReplaceAll(log, "Fixture GPU", "llvmpipe"),
				"missing suite": strings.Replace(log, "=== SUITE room", "room", 1),
				"failed test":   strings.Replace(log, "--- PASS:", "--- FAIL:", 1),
				"missing GI":    strings.Replace(log, "ComputeParity/AutomaticGI", "ComputeParity/missing", 1),
				"truncated":     strings.TrimSuffix(log, "Qualification passed\n"),
			} {
				write(bad)
				if _, err := verifyEvidence(dir, host, "test-revision"); err == nil {
					t.Error("accepted", name)
				}
			}
			write(log)
			fixturePNG(t, dir, "room-left.png", 512, 384, 19)
			if _, err := verifyEvidence(dir, host, "test-revision"); err == nil {
				t.Error("accepted replaced room capture")
			}
		})
	}
}

func TestCaptureSummary(t *testing.T) {
	dir, _ := evidenceFixture(t, "linux")
	fixturePNG(t, dir, "spirv.png", 64, 32, 1)
	if _, err := captureSummary(dir); err == nil {
		t.Error("accepted divergent shader images")
	}
	fixturePNG(t, dir, "spirv.png", 64, 32, 255)
	fixturePNG(t, dir, "room-right.png", 1, 1, 0)
	if _, err := captureSummary(dir); err == nil {
		t.Error("accepted wrong room resolution")
	}
	if err := os.Remove(filepath.Join(dir, "wgsl.png")); err != nil {
		t.Fatal(err)
	}
	if _, err := captureSummary(dir); err == nil {
		t.Error("accepted missing file")
	}
}
