package main

import (
	"bytes"
	_ "embed"
	"encoding/base64"
	"html/template"
	"image"
	"image/png"
	"os"
	"slices"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render"
)

//go:embed lighting.html
var page string

type lightingReport struct {
	Traversal, GI string
	Bounces       int
	Direct        bool
	Shots         map[string][]snapshot
}
type snapshot struct {
	X         float32
	Name, PNG string
	Memory    uint64
	Passes    []render.PassSample
}

func (r *lightingReport) add(x float32, name, mode string, img image.Image, passes []render.PassSample, stats gfx.RenderStats) error {
	var data bytes.Buffer
	if err := png.Encode(&data, img); err != nil {
		return err
	}
	if r.Shots == nil {
		r.Shots = make(map[string][]snapshot)
	}
	r.Shots[mode] = append(r.Shots[mode], snapshot{x, name, base64.StdEncoding.EncodeToString(data.Bytes()), stats.Memory.Total, slices.Clone(passes)})
	return nil
}
func (r *lightingReport) save(path string) error {
	tmpl, err := template.New("lighting").Parse(page)
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	if err = tmpl.Execute(&buf, r); err != nil {
		return err
	}
	return os.WriteFile(path, buf.Bytes(), 0644)
}
