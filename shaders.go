package render

import (
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"strconv"
	"strings"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/dynamicgi/photometry"
	"github.com/trogonengine/render/dynamicgi/windfield"
	"github.com/trogonengine/render/wgsl"
)

// builtinShaders are the renderer's WGSL files. Programs and includable
// files share the directory; gpu_gen.go is generated from it.
//
//go:embed shaders/*.wgsl
var builtinShaders embed.FS

// IncludeFunc resolves a WGSL #include name that is not one of the
// renderer's own files (frame.wgsl, material.wgsl, pbr.wgsl, ...): asset
// shaders and their libraries.
type IncludeFunc func(name string) (string, error)

// srcLoc is where a line of an expanded shader came from.
type srcLoc struct {
	file string
	line int32
}

// source is a shader with its includes expanded and a map from each line
// back to the file and line it came from, for error messages.
type source struct {
	text    string
	lines   []srcLoc
	builtin bool // false on reload, even for a built-in program
}

// Native bytecode bypasses the backend's WGSL interface checks. Only
// embedded programs with known layouts may take this optional device path.
// A name or label supplied by the application never selects it.
func createBuiltinShader(dev gfx.Device, desc *gfx.ShaderDesc) (gfx.ShaderID, error) {
	if d, ok := dev.(interface {
		CreateBuiltinShader(*gfx.ShaderDesc) (gfx.ShaderID, error)
	}); ok {
		return d.CreateBuiltinShader(desc)
	}
	return dev.CreateShader(desc)
}

// builtinFile returns one of the renderer's WGSL files.
func builtinFile(name string) (string, bool) {
	if name == "prior_wind.wgsl" {
		// Generate both evaluations from the same field used for raster,
		// deformed ray geometry and GI. Only the uniform source changes.
		return strings.NewReplacer("wind_position", "prior_wind_position", "frame.wind", "frame.prior_wind").Replace(windfield.WGSL), true
	}
	if name == "profile.wgsl" {
		return photometry.WGSL, true
	}
	if name == "wind.wgsl" {
		return windfield.WGSL, true
	}
	if text, ok := lookFile(name); ok {
		return text, true
	}
	if text, ok := styleFile(name); ok {
		return text, true
	}
	b, err := fs.ReadFile(builtinShaders, "shaders/"+name)
	if err != nil {
		return "", false
	}
	return string(b), true
}

// expand replaces each `#include "name"` line of src with the named file,
// recursively. A file is included once per shader; later includes of it
// become empty lines. The renderer's files come first, then include.
func expand(file, src string, include IncludeFunc) (source, error) {
	var out source
	var b strings.Builder
	seen := map[string]bool{file: true}
	var walk func(file, src string, depth int) error
	walk = func(file, src string, depth int) error {
		if depth > 16 {
			return fmt.Errorf("%s: includes nested deeper than 16", file)
		}
		lines := strings.SplitAfter(src, "\n")
		for i, line := range lines {
			if line == "" {
				continue
			}
			trimmed := strings.TrimSpace(line)
			if rest, ok := strings.CutPrefix(trimmed, "#include"); ok {
				name, err := strconv.Unquote(strings.TrimSpace(rest))
				if err != nil || name == "" {
					return fmt.Errorf("%s:%d: #include needs a quoted name", file, i+1)
				}
				if seen[name] {
					b.WriteString("\n")
					out.lines = append(out.lines, srcLoc{file, int32(i + 1)})
					continue
				}
				seen[name] = true
				text, ok := builtinFile(name)
				if !ok {
					if include == nil {
						return fmt.Errorf("%s:%d: #include %q: no such file", file, i+1, name)
					}
					if text, err = include(name); err != nil {
						return fmt.Errorf("%s:%d: #include %q: %w", file, i+1, name, err)
					}
				}
				if !strings.HasSuffix(text, "\n") {
					text += "\n"
				}
				if err := walk(name, text, depth+1); err != nil {
					return err
				}
				continue
			}
			b.WriteString(line)
			if !strings.HasSuffix(line, "\n") {
				b.WriteString("\n")
			}
			out.lines = append(out.lines, srcLoc{file, int32(i + 1)})
		}
		return nil
	}
	if err := walk(file, src, 0); err != nil {
		return source{}, err
	}
	out.text = b.String()
	return out, nil
}

// lineRefs finds line numbers in compiler messages, best first: "12:5"
// (line and column, as naga reports them), then "line 12".
func lineRefs() []*regexp.Regexp {
	return []*regexp.Regexp{
		regexp.MustCompile(`(?:^|[\s:(\[])(\d+):\d+(?:$|[\s:)\]])`),
		regexp.MustCompile(`line (\d+)`),
	}
}

// locate adds the source file and line to a compiler error that names a
// line of the expanded shader, as a [gfx.ShaderError].
func (s *source) locate(err error) error {
	if err == nil || len(s.lines) == 0 {
		return err
	}
	for _, re := range lineRefs() {
		for _, m := range re.FindAllStringSubmatch(err.Error(), -1) {
			n, convErr := strconv.Atoi(m[1])
			if convErr != nil || n < 1 || n > len(s.lines) {
				continue
			}
			l := s.lines[n-1]
			return &gfx.ShaderError{File: l.file, Line: int(l.line), Err: err}
		}
	}
	return err
}

// checkHostLayouts parses WGSL and compares every host-shareable struct
// that also exists in the generated Go code with its generated layout: a
// shader whose Frame, Material, ... differ from the Go side would read
// garbage, so it is refused.
func checkHostLayouts(file, text string) error {
	var m wgsl.Module
	if err := m.Parse(file, text); err != nil {
		return err
	}
	want := make(map[string]wgsl.StructLayout)
	for _, l := range gpuStructLayouts() {
		want[l.Name] = l
	}
	var errs []error
	for _, s := range m.Structs {
		w, ok := want[s.Name]
		if !ok {
			continue
		}
		got, err := m.Layout(s)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if !got.Equal(w) {
			errs = append(errs, fmt.Errorf("%s:%d: struct %s does not match the renderer's layout (size %d, want %d); regenerate with go generate ./plugins/render",
				s.File, s.Line, s.Name, got.Size, w.Size))
		}
	}
	return errors.Join(errs...)
}
