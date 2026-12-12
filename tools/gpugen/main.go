// Command gpugen generates the Go side of the renderer's GPU-facing structs
// and bind-group layouts from its WGSL (blueprint §6, §15.12: structs are
// generated from the shaders, never hand-synced). Run it with go generate
// from plugins/render:
//
//	//go:generate go run ../../tools/gpugen -dir shaders -out gpu_gen.go -pkg render
//
// It reads every .wgsl file in -dir, and writes -out (see
// [wgsl.Generate] for what it contains). With -check it writes nothing and
// fails if -out is not what it would write; CI's `go generate` drift check
// and the renderer's TestGeneratedGPUCodeUpToDate catch a stale file too.
package main

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/trogonengine/render/wgsl"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "gpugen:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	fs := flag.NewFlagSet("gpugen", flag.ContinueOnError)
	dir := fs.String("dir", "shaders", "directory of .wgsl files")
	out := fs.String("out", "gpu_gen.go", "output Go file")
	pkg := fs.String("pkg", "render", "Go package name")
	check := fs.Bool("check", false, "fail if -out is stale instead of writing it")
	if err := fs.Parse(args); err != nil {
		return err
	}
	ents, err := os.ReadDir(*dir)
	if err != nil {
		return err
	}
	var srcs []wgsl.Source
	for _, e := range ents {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".wgsl") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(*dir, e.Name()))
		if err != nil {
			return err
		}
		srcs = append(srcs, wgsl.Source{Name: e.Name(), Text: string(b)})
	}
	code, err := wgsl.Generate(*pkg, srcs)
	if err != nil {
		return err
	}
	if *check {
		old, err := os.ReadFile(*out)
		if err != nil {
			return err
		}
		if !bytes.Equal(old, code) {
			return fmt.Errorf("%s is stale: run go generate", *out)
		}
		return nil
	}
	return os.WriteFile(*out, code, 0o644)
}
