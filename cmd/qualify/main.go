// Command qualify runs the native backend tests from the renderer checkout.
// Use the host's native backend. A missing, skipped or substituted test fails qualification.
package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

var bundled string // set at build time by bundle.sh

func main() {
	if err := qualify(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func qualify() error {
	backend := map[string]string{"linux": "Vulkan", "windows": "DX12", "darwin": "Metal"}[runtime.GOOS]
	if backend == "" {
		return fmt.Errorf("unsupported qualification host %s", runtime.GOOS)
	}
	names := []string{"TestPlatformDelivery", "Test" + backend + "BuiltinParity", "Test" + backend + "CrossBitCount"}
	var commands []*exec.Cmd
	var log io.Writer = os.Stdout
	if bundled == "yes" {
		path, err := os.Executable()
		if err != nil {
			return err
		}
		dir := filepath.Dir(path)
		file, err := os.CreateTemp(dir, "qualify-"+runtime.GOOS+"-*.log")
		if err != nil {
			return err
		}
		defer file.Close()
		fmt.Println("Saving", file.Name())
		log = io.MultiWriter(os.Stdout, file)
		for i, pkg := range []string{"render", "wgpu"} {
			exe := filepath.Join(dir, pkg+".test")
			if runtime.GOOS == "windows" {
				exe += ".exe"
			}
			selected := names[:2]
			if i == 1 {
				selected = names[2:]
			}
			commands = append(commands, exec.Command(exe, "-test.v", "-test.timeout=10m", "-test.run=^("+strings.Join(selected, "|")+")$"))
		}
	} else {
		commands = append(commands, exec.Command("go", "test", "-count=1", "-timeout=10m", "-p=1", "-v", "-run", "^("+strings.Join(names, "|")+")$", ".", "./wgpu"))
	}
	fmt.Fprintln(log, runtime.GOOS, runtime.GOARCH, runtime.Version(), backend)
	var result bytes.Buffer
	var failure error
	for _, cmd := range commands {
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOD3_GFX_BACKEND="+strings.ToLower(backend))
		cmd.Stdout = io.MultiWriter(log, &result)
		cmd.Stderr = cmd.Stdout
		if err := cmd.Run(); err != nil {
			failure = errors.Join(failure, err)
		}
	}
	if bytes.Contains(result.Bytes(), []byte("--- SKIP:")) {
		failure = errors.Join(failure, errors.New("test skipped"))
	}
	for _, n := range names {
		if !bytes.Contains(result.Bytes(), []byte("--- PASS: "+n+" (")) {
			failure = errors.Join(failure, fmt.Errorf("missing result for %s", n))
		}
	}
	if failure != nil {
		fmt.Fprintln(log, "Qualification failed", failure)
		return failure
	}
	fmt.Fprintln(log, "Qualification passed")
	return nil
}
