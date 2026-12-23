package main

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"image/png"
	"io"
	"os"
	"strings"
)

// Read only the fixed evidence files. A returned directory can be checked
// on another platform without starting any of its binaries.
func readEvidence(root *os.Root, name string, limit int64) ([]byte, error) {
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%s exceeds %d bytes", name, limit)
	}
	return data, nil
}

// Record the files actually produced by the tests. A checksum detects
// accidental changes in transit, not the provenance of a capture.
func captureSummary(dir string) (string, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	var out strings.Builder
	var reference []byte
	for _, name := range []string{"wgsl.png", "spirv.png", "room-left.png", "room-right.png", "room-blocked.png"} {
		data, err := readEvidence(root, name, 2<<20)
		if err != nil {
			return "", err
		}
		width, height := 64, 32
		if strings.HasPrefix(name, "room-") {
			width, height = 512, 384
		}
		config, err := png.DecodeConfig(bytes.NewReader(data))
		if err != nil || config.Width != width || config.Height != height {
			return "", fmt.Errorf("expected a %dx%d PNG for %s", width, height, name)
		}
		if _, err := png.Decode(bytes.NewReader(data)); err != nil {
			return "", fmt.Errorf("%s: %w", name, err)
		}
		// Both paths encode the same NRGBA layout with the same Go encoder.
		if name == "wgsl.png" {
			reference = data
		}
		if name == "spirv.png" && !bytes.Equal(reference, data) {
			return "", fmt.Errorf("WGSL and SPIR-V captures differ")
		}
		fmt.Fprintf(&out, "Capture %s %x\n", name, sha256.Sum256(data))
	}
	return out.String(), nil
}

func verifyEvidence(dir, host, rev string) (string, error) {
	backend := nativeBackends[host]
	if backend == "" {
		return "", fmt.Errorf("unknown qualification host %q", host)
	}
	if rev == "" || rev == "unversioned" {
		return "", fmt.Errorf("verify with a versioned qualification bundle")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	data, err := readEvidence(root, "qualify.log", 16<<20)
	if err != nil {
		return "", err
	}
	header, log, _ := strings.Cut(string(data), "\n")
	arch := "amd64"
	if host == "darwin" {
		arch = "arm64"
	}
	fields := strings.Fields(header)
	if len(fields) != 5 || fields[0] != host || fields[1] != arch || fields[3] != backend || fields[4] != rev {
		return "", fmt.Errorf("expected %s/%s %s revision %s, got %q", host, arch, backend, rev, header)
	}
	summary, err := captureSummary(dir)
	if err != nil {
		return "", err
	}
	log, ok := strings.CutSuffix(log, summary+"Qualification passed\n")
	if !ok {
		return "", fmt.Errorf("incomplete qualification or mismatched capture checksums")
	}
	sections := strings.Split(log, "=== SUITE ")
	suites := nativeSuites(backend)
	if len(sections) != len(suites)+1 || sections[0] != "" {
		return "", fmt.Errorf("expected %d suite reports", len(suites))
	}
	var adapter string
	for i, s := range suites {
		name, result, _ := strings.Cut(sections[i+1], "\n")
		if name != s.binary {
			return "", fmt.Errorf("expected suite %s, got %s", s.binary, name)
		}
		current, err := s.check(result, strings.ToLower(backend))
		if err != nil {
			return "", fmt.Errorf("%s: %w", name, err)
		}
		if adapter != "" && adapter != current {
			return "", fmt.Errorf("%s: adapter changed: %s", name, current)
		}
		adapter = current
	}
	return adapter, nil
}
