package render

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/core/contracts/gfx/ibl"
	"github.com/trogonengine/render/bc"
	"github.com/trogonengine/render/null"
	"github.com/trogonengine/render/wgsl"
)

// gpu_gen.go is what tools/gpugen makes of shaders/ today: the Go structs
// and bind-group layouts cannot drift from the WGSL.
func TestGeneratedGPUCodeUpToDate(t *testing.T) {
	ents, err := os.ReadDir("shaders")
	if err != nil {
		t.Fatal(err)
	}
	var srcs []wgsl.Source
	for _, e := range ents {
		if !strings.HasSuffix(e.Name(), ".wgsl") {
			continue
		}
		b, err := os.ReadFile(filepath.Join("shaders", e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		srcs = append(srcs, wgsl.Source{Name: e.Name(), Text: string(b)})
	}
	want, err := wgsl.Generate("render", srcs)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile("gpu_gen.go")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatal("gpu_gen.go is stale: run go generate ./plugins/render")
	}
}

// Every built-in program expands, parses, and uses the generated layouts.
func TestBuiltinShadersMatchLayouts(t *testing.T) {
	for _, b := range builtinPrograms() {
		text, ok := builtinFile(b.file)
		if !ok {
			t.Fatalf("%s: missing", b.file)
		}
		src, err := expand(b.file, text, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := checkHostLayouts(b.file, src.text); err != nil {
			t.Errorf("%s: %v", b.name, err)
		}
	}
	// A struct that differs from the Go side is refused.
	bad := "struct Material { base_color: vec4<f32>, emissive: vec3<f32>, }\n"
	if err := checkHostLayouts("bad.wgsl", bad); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("drifted struct: %v", err)
	}
}

func TestIncludes(t *testing.T) {
	files := map[string]string{
		"a.wgsl": "#include \"b.wgsl\"\nfn a() {}\n",
		"b.wgsl": "fn b() {}\nfn b2() {}\n",
	}
	inc := func(name string) (string, error) {
		if s, ok := files[name]; ok {
			return s, nil
		}
		return "", errors.New("not found")
	}
	src, err := expand("main.wgsl", "#include \"a.wgsl\"\n#include \"b.wgsl\"\n#include \"frame.wgsl\"\nfn main() {}\n", inc)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(src.text, "fn b()") != 1 || !strings.Contains(src.text, "var<uniform> frame: Frame") ||
		strings.Count(src.text, "struct Frame") != 1 {
		t.Fatalf("include once, renderer files first:\n%s", src.text)
	}
	if len(src.lines) != strings.Count(src.text, "\n") {
		t.Fatalf("%d line records for %d lines", len(src.lines), strings.Count(src.text, "\n"))
	}
	// An error on a line of b.wgsl names it.
	line := strings.Count(src.text[:strings.Index(src.text, "fn b2")], "\n") + 1
	for _, msg := range []string{"wgsl:%d:3: unknown identifier", `shader "x": parse error: %d:11: expected`, "error at line %d"} {
		err := src.locate(fmt.Errorf(msg, line))
		if !strings.Contains(err.Error(), "(at b.wgsl:2)") {
			t.Errorf("located %q = %v", msg, err)
		}
	}
	if _, err := expand("m.wgsl", "#include \"nope.wgsl\"\n", inc); err == nil || !strings.Contains(err.Error(), "m.wgsl:1") {
		t.Fatalf("missing include: %v", err)
	}
	if _, err := expand("m.wgsl", "#include nope\n", nil); err == nil {
		t.Fatal("unquoted include accepted")
	}
}

func waitPipelines(t *testing.T, r *Renderer) {
	t.Helper()
	waitSettled(t, r.Pipelines())
}

// A material's pipelines build in the background; until they are ready its
// draws are left out and the renderer is not settled; then it settles.
func TestMaterialSettles(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, dev)
	m, _ := r.CreateMesh(cube())
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	// The builder is held back until the first frame has been drawn.
	gate := make(chan struct{})
	r.cache.mu.Lock()
	r.cache.queue = append(r.cache.queue, gfx.PipelineKey{Shader: "test.gate"})
	r.cache.pending[gfx.PipelineKey{Shader: "test.gate"}] = struct{}{}
	r.cache.mu.Unlock()
	_ = r.RegisterShader(&gfx.ShaderProgram{Name: "test.gate", WGSL: "gate"})
	r.cache.gate = gate
	mat, err := r.CreateMaterial(&gfx.MaterialDesc{Label: "red", Features: []string{"UNLIT"},
		Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 0, 0, 1}}})
	if err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{m}, 2)
	p.Revision = 7
	p.Instances[0].Material = mat
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	if s := r.Settled(7); s.Settled || !s.Incomplete || s.PendingPipelines == 0 || r.Stats().SkippedDraws == 0 {
		t.Fatalf("settled with a pending material: %+v", s)
	}
	close(gate)
	waitPipelines(t, r)
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	if s := r.Settled(7); !s.Settled || s.Revision != 7 {
		t.Fatalf("not settled: %+v", s)
	}
	if s := r.Settled(8); s.Settled {
		t.Fatal("settled for a revision not drawn yet")
	}
	if s := r.Stats(); s.Pipelines.InFrame != 0 || s.Pipelines.Background == 0 {
		t.Fatalf("pipeline stats %+v", s.Pipelines)
	}
	if _, err := r.CreateMaterial(&gfx.MaterialDesc{Features: []string{"NOPE"}}); err == nil {
		t.Fatal("unknown feature accepted")
	}
	if _, err := r.CreateMaterial(&gfx.MaterialDesc{Textures: gfx.MaterialTextures{BaseColor: 12345}}); !errors.Is(err, gfx.ErrInvalidHandle) {
		t.Fatalf("unknown texture: %v", err)
	}
	if err := r.DestroyMaterial(mat); err != nil {
		t.Fatal(err)
	}
	if err := r.DestroyMaterial(mat); !errors.Is(err, gfx.ErrInvalidHandle) {
		t.Fatalf("second destroy: %v", err)
	}
	if err := r.Render(p); err != nil { // a destroyed material is skipped
		t.Fatal(err)
	}
}

// badShader rejects WGSL containing BAD the way a backend does: with the
// line of the error.
func badShader(src string) error {
	for i, l := range strings.Split(src, "\n") {
		if strings.Contains(l, "BAD") {
			return fmt.Errorf("wgsl:%d:5: unknown identifier BAD", i+1)
		}
	}
	return nil
}

const customShader = `#include "frame.wgsl"
#include "lit_pass.wgsl"
#include "material.wgsl"
#include "mesh.wgsl"
@vertex fn vs_main(in: VSIn) -> @builtin(position) @invariant vec4<f32> { return clip_position(in); }
@fragment fn fs_main() -> @location(0) vec4<f32> { return material.base_color; }
`

// §3 error policy: a material whose shader does not compile draws with the
// error material, and a bad hot reload keeps the last good shader.
func TestErrorMaterialAndReload(t *testing.T) {
	r, dev := newRenderer(t, null.Config{RejectShader: badShader}, Config{})
	defer closeAll(t, r, dev)
	m, _ := r.CreateMesh(cube())
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	prog := func(src string) *gfx.ShaderProgram { return r.MaterialProgram("test.custom", src) }
	if err := r.RegisterShader(prog(strings.Replace(customShader, "material.base_color", "BAD", 1))); err != nil {
		t.Fatal(err)
	}
	mat, err := r.CreateMaterial(&gfx.MaterialDesc{Label: "custom", Shader: "test.custom"})
	if err != nil {
		t.Fatal(err)
	}
	waitPipelines(t, r)
	p := packet([]gfx.MeshID{m}, 3)
	p.Views[0].View = mgl32.Translate3D(-1, 0, -8) // every instance in view
	p.Instances[1].Material = mat
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	errPipe, _ := r.cache.Lookup(errorKey(false))
	if !drew(dev.LastSubmit(), errPipe) || r.Stats().Shaders.ErrorDraws != 1 {
		t.Fatalf("the failed material did not draw with the error material: %+v", r.Stats().Shaders)
	}
	if s := r.Settled(0); !s.Settled {
		t.Fatalf("a frame drawn with the error material is still settled: %+v", s)
	}

	// Fixing the shader by hot reload builds the material's pipelines.
	if err := r.ReloadShader("test.custom", customShader); err != nil {
		t.Fatal(err)
	}
	waitPipelines(t, r)
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	good, ok := r.cache.Lookup(r.mustMaterial(mat).lit)
	if !ok || !drew(dev.LastSubmit(), good) || r.Stats().Shaders.ErrorDraws != 1 {
		t.Fatalf("after the fix: built %v, stats %+v", ok, r.Stats().Shaders)
	}

	// A bad reload of the built-in PBR shader keeps every pipeline, and the
	// error names the file and line.
	lit := LitKey(hdrFormat, 0)
	before, _ := r.cache.Lookup(lit)
	text, _ := builtinFile("pbr.wgsl")
	bad, _ := builtinFile("lit.wgsl")
	_ = text
	bad = strings.Replace(bad, "let v = normalize", "let v = BAD + normalize", 1)
	err = r.ReloadShader(LitShader, bad)
	if err == nil || !strings.Contains(err.Error(), "(at god3.pbr:") {
		t.Fatalf("bad reload: %v", err)
	}
	after, _ := r.cache.Lookup(lit)
	if after != before {
		t.Fatal("a failed reload replaced the pipeline")
	}
	if s := r.Stats().Shaders; s.Reloads != 1 || s.ReloadFailures != 1 {
		t.Fatalf("shader stats %+v", s)
	}
	// A good reload replaces it; the old one is freed after the GPU.
	good2, _ := builtinFile("lit.wgsl")
	if err := r.ReloadShader(LitShader, good2+"\n// edited\n"); err != nil {
		t.Fatal(err)
	}
	if now, _ := r.cache.Lookup(lit); now == before {
		t.Fatal("a good reload kept the old pipeline")
	}
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	if err := r.ReloadShader("nope", "x"); !errors.Is(err, gfx.ErrUnknownShader) {
		t.Fatalf("unknown program: %v", err)
	}
}

func drew(l gfx.CommandList, pipe gfx.PipelineID) bool {
	bound := false
	for _, c := range l.Cmds {
		switch c.Op {
		case gfx.OpSetPipeline:
			bound = gfx.PipelineID(c.ID) == pipe
		case gfx.OpDrawIndexed:
			if bound {
				return true
			}
		}
	}
	return false
}

func checker(w, h uint32) []byte {
	b := make([]byte, w*h*4)
	for y := range h {
		for x := range w {
			v := byte(40)
			if (x/4+y/4)%2 == 0 {
				v = 220
			}
			copy(b[(y*w+x)*4:], []byte{v, v / 2, 255 - v, 255})
		}
	}
	return b
}

// BC textures upload compressed when the device has BC and are decoded to
// RGBA8 when it does not (decision 0003); memory is accounted by tag.
func TestTextureUploadBC(t *testing.T) {
	for _, hasBC := range []bool{true, false} {
		var feat gfx.Features
		if hasBC {
			feat = gfx.FeatureTextureCompressionBC
		}
		r, dev := newRenderer(t, null.Config{Features: feat}, Config{})
		before := r.Stats().Memory.Live[gfx.MemTexture]
		var mips [][]byte
		for lvl := range uint32(3) {
			w, h := gfx.MipSize(16, 16, lvl)
			enc, err := bc.Encode(gfx.FormatBC1RGBAUnormSRGB, w, h, checker(w, h))
			if err != nil {
				t.Fatal(err)
			}
			mips = append(mips, enc)
		}
		id, err := r.UploadTexture(&gfx.TextureData{Label: "bc1", Width: 16, Height: 16, Format: gfx.FormatBC1RGBAUnormSRGB, Mips: mips})
		if err != nil {
			t.Fatal(err)
		}
		grew := r.Stats().Memory.Live[gfx.MemTexture] - before
		want := gfx.LevelBytes(gfx.FormatBC1RGBAUnorm, 16, 16, 0) + gfx.LevelBytes(gfx.FormatBC1RGBAUnorm, 16, 16, 1) +
			gfx.LevelBytes(gfx.FormatBC1RGBAUnorm, 16, 16, 2)
		if !hasBC {
			want = (16*16 + 8*8 + 4*4) * 4
		}
		if grew != want {
			t.Errorf("BC %v: texture memory grew %d, want %d", hasBC, grew, want)
		}
		mat, err := r.CreateMaterial(&gfx.MaterialDesc{Textures: gfx.MaterialTextures{BaseColor: id}})
		if err != nil {
			t.Fatal(err)
		}
		_ = r.DestroyMaterial(mat)
		if err := r.DestroyTexture(id); err != nil {
			t.Fatal(err)
		}
		if err := r.DestroyTexture(id); !errors.Is(err, gfx.ErrInvalidHandle) {
			t.Fatalf("second destroy: %v", err)
		}
		closeAll(t, r, dev)
	}
	r, dev := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, dev)
	for _, bad := range []gfx.TextureData{
		{Width: 4, Height: 4, Format: gfx.FormatRGBA8Unorm, Mips: [][]byte{make([]byte, 63)}},
		{Width: 6, Height: 6, Format: gfx.FormatBC1RGBAUnorm, Mips: [][]byte{make([]byte, 32)}},
		{Width: 4, Height: 4, Format: gfx.FormatDepth32Float, Mips: [][]byte{make([]byte, 64)}},
		{Width: 4, Height: 4, Format: gfx.FormatRGBA8Unorm},
	} {
		if _, err := r.UploadTexture(&bad); err == nil {
			t.Errorf("bad texture %+v accepted", bad.Format)
		}
	}
}

// Over the VRAM budget, uploads drop their top mip levels and are counted
// (§6 streaming budget).
func TestVRAMBudgetDropsMips(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, dev)
	r.cfg.VRAMBudget = r.Stats().Memory.Total + 32*32*4*2 // room for a 32x32 chain, not 64x64
	var mips [][]byte
	for lvl := range gfx.MipCount(64, 64) {
		w, h := gfx.MipSize(64, 64, lvl)
		mips = append(mips, checker(w, h))
	}
	if _, err := r.UploadTexture(&gfx.TextureData{Label: "big", Width: 64, Height: 64, Format: gfx.FormatRGBA8Unorm, Mips: mips}); err != nil {
		t.Fatal(err)
	}
	s := r.Stats().Memory
	if s.DroppedMips != 1 || s.OverBudget != 0 || s.Total > s.Budget {
		t.Fatalf("memory %+v, want one mip dropped and the texture within budget", s)
	}
	if s.Live[gfx.MemTexture] == 0 || s.Live[gfx.MemRenderTarget] != 0 || s.Live[gfx.MemShadow] == 0 {
		t.Fatalf("memory by tag %v", s.Live)
	}
	// A budget that a single level cannot fit is counted as over budget.
	r.cfg.VRAMBudget = 1
	if _, err := r.UploadTexture(&gfx.TextureData{Label: "big2", Width: 64, Height: 64, Format: gfx.FormatRGBA8Unorm, Mips: mips}); err != nil {
		t.Fatal(err)
	}
	if s := r.Stats().Memory; s.OverBudget != 1 || s.DroppedMips != 1+6 {
		t.Fatalf("memory %+v", s)
	}
}

// Light selection (decision 0006, option B): the brightest 8 at the
// camera, ties by index, a bonus for last frame's picks, and the lights
// past 256 and the shadows past the 12 slots counted (a spot takes one slot, a point
// light six).
func TestLightSelection(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, dev)
	m, _ := r.CreateMesh(cube())
	_ = r.PrewarmBuiltins()
	p := packet([]gfx.MeshID{m}, 1)
	for i := range 12 {
		p.Lights = append(p.Lights, gfx.Light{Type: gfx.LightSpot, Position: mgl32.Vec3{float32(i), 2, 0},
			Direction: mgl32.Vec3{0, -1, 0}, Color: mgl32.Vec3{1, 1, 1}, Intensity: 10, Range: 50, Shadows: true})
	}
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	shadowPasses := func() int {
		n := 0
		for _, d := range dev.LastSubmit().Passes {
			if d.Color.Target == 0 && d.Depth.Target == r.shared.shadowMap {
				n++
			}
		}
		return n
	}
	s := r.Stats().Lights
	if s.Lights != 12 || s.Overflow != 0 || s.Shadowed != 12 || s.ShadowOverflow != 0 {
		t.Fatalf("light stats %+v", s)
	}
	// Twelve shadowed spots and no sun: twelve shadow-map passes.
	if n := shadowPasses(); n != 12 {
		t.Fatalf("%d shadow passes, want 12", n)
	}
	// Past DefaultLocalLights, the rest are counted and left out. (Small lights,
	// in view, so the clusters do not overflow.)
	p.Lights = p.Lights[:0]
	for i := range DefaultLocalLights + 44 {
		p.Lights = append(p.Lights, gfx.Light{Type: gfx.LightPoint,
			Position: mgl32.Vec3{float32(i%15)/7 - 1, float32(i/15%20)/10 - 1, -1.5},
			Color:    mgl32.Vec3{1, 1, 1}, Intensity: 1, Range: 0.6})
	}
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	if s := r.Stats().Lights; s.Lights != DefaultLocalLights || s.Overflow != 44 || s.ClusterOverflow != 0 {
		t.Fatalf("many-light stats %+v", s)
	}
	// Three shadowed point lights: two fill the 12 slots, one overflows.
	p.Lights = p.Lights[:0]
	for i := range 3 {
		p.Lights = append(p.Lights, gfx.Light{Type: gfx.LightPoint, Position: mgl32.Vec3{float32(i), 2, 0},
			Color: mgl32.Vec3{1, 1, 1}, Intensity: 10, Range: 50, Shadows: true})
	}
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	if s := r.Stats().Lights; s.Lights != 3 || s.Shadowed != 2 || s.ShadowOverflow != 1 {
		t.Fatalf("point light stats %+v", s)
	}
	if n := shadowPasses(); n != 12 {
		t.Fatalf("%d shadow passes, want 12", n)
	}

	// Hysteresis: light 1 is a little brighter than light 0 now, but light
	// 0 was picked last frame and keeps its place.
	lights := []gfx.Light{
		{Position: mgl32.Vec3{0, 0, 2}, Color: mgl32.Vec3{1, 1, 1}, Intensity: 10},
		{Position: mgl32.Vec3{0, 0, 2}, Color: mgl32.Vec3{1, 1, 1}, Intensity: 11},
	}
	picked := []uint64{4, 0}
	if got := r.selectLights(lights, mgl32.Vec3{}, picked, 5); got[0] != 0 {
		t.Fatalf("order %v: hysteresis did not keep light 0 first", got)
	}
	if got := r.selectLights(lights, mgl32.Vec3{}, nil, 0); got[0] != 1 {
		t.Fatalf("order %v without history: want the brighter light 1 first", got)
	}
	lights[1].Intensity = 10
	if got := r.selectLights(lights, mgl32.Vec3{}, nil, 0); !slices.Equal(got, []int32{0, 1}) {
		t.Fatalf("tie order %v, want by index", got)
	}
}

// Built-in passes run in their slots; a pass before PassPost draws into
// the HDR target and one after it onto the tone-mapped output.
func TestBuiltinPassOrder(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, dev)
	var ran []string
	targets := map[string]gfx.TextureID{}
	_ = r.RegisterPass(gfx.PassOpaque, ctxPass{"mine-opaque", &ran, targets})
	_ = r.RegisterPass(gfx.PassOverlay, ctxPass{"mine-overlay", &ran, targets})
	want := "shadows cluster-cull volume-light depth-prepass ssao raytrace capsule-shadows path caustics volume-shadows shading-rate opaque mine-opaque path-resolve caustics-add decals fog-volumes sky-tables sky sky-air clouds aurora halo cloud-draw rainbow lightning fog fog-draw liquid particle-depth path-glass particle simulation transparent billboards particle draws lens bloom tonemap mine-overlay"
	if got := strings.Join(r.PassNames(), " "); got != want {
		t.Fatalf("passes %q, want %q", got, want)
	}
	if err := r.Render(packet([]gfx.MeshID{1}, 0)); err != nil {
		t.Fatal(err)
	}
	if dev.Label(targets["mine-opaque"].Resource()) != "view0.hdr" || dev.Label(targets["mine-overlay"].Resource()) != "view0.color" {
		t.Fatalf("pass targets %v", targets)
	}
}

type ctxPass struct {
	name    string
	ran     *[]string
	targets map[string]gfx.TextureID
}

func (p ctxPass) Name() string { return p.name }
func (p ctxPass) Encode(ctx *gfx.PassContext) error {
	*p.ran = append(*p.ran, p.name)
	p.targets[p.name] = ctx.Color
	return nil
}

// Room probes are captured at the first frame that places them, used by
// the instances inside their box, and captured again on request.
func TestProbeCapture(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{ProbeSize: 16})
	defer closeAll(t, r, dev)
	m, _ := r.CreateMesh(cube())
	_ = r.PrewarmBuiltins()
	pr, err := r.CreateProbe("room")
	if err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{m}, 3) // instances at x = 0, 1, 2
	p.Sun.Shadows = true
	p.Probes = []gfx.ProbePlacement{{Probe: pr, Position: mgl32.Vec3{1, 0, 0},
		BoxMin: mgl32.Vec3{0.5, -1, -1}, BoxMax: mgl32.Vec3{3, 1, 1}}}
	if s := r.Settled(0); s.Settled {
		t.Fatal("settled before any frame")
	}
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	if s := r.Stats(); s.ProbeCaptures != 2 { // the sky, then the probe
		t.Fatalf("captures %d, want 2", s.ProbeCaptures)
	}
	if s := r.Settled(0); !s.Settled || s.PendingProbes != 0 {
		t.Fatalf("not settled after the capture: %+v", s)
	}
	// Instances 1 and 2 are in the box (probe index 1); instance 0 is not.
	for j, want := range []uint32{0, 1, 1} {
		got := uint32(r.instData[j*instanceStride+80]) // little-endian low byte
		if got != want {
			t.Errorf("instance %d probe %d, want %d", j, got, want)
		}
	}
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	if r.Stats().ProbeCaptures != 2 {
		t.Fatal("a captured probe was captured again")
	}
	if err := r.CaptureProbe(pr); err != nil {
		t.Fatal(err)
	}
	if s := r.Settled(0); s.Settled || s.PendingProbes != 1 {
		t.Fatalf("settled with a capture pending: %+v", s)
	}
	if err := r.Render(p); err != nil || r.Stats().ProbeCaptures != 3 {
		t.Fatalf("recapture: %v, %d", err, r.Stats().ProbeCaptures)
	}
	// A new sky recaptures the environment and the probes that saw it.
	p.Environment.Sky = gfx.Sky{Zenith: mgl32.Vec3{0.2, 0.3, 0.8}, Horizon: mgl32.Vec3{0.8, 0.8, 0.9}}
	if err := r.Render(p); err != nil || r.Stats().ProbeCaptures != 5 {
		t.Fatalf("new sky: %v, %d captures", err, r.Stats().ProbeCaptures)
	}
	// Slots run out at MaxProbes.
	for range MaxProbes - 1 {
		if _, err := r.CreateProbe("x"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.CreateProbe("one too many"); err == nil {
		t.Fatal("more probes than slots")
	}
	if err := r.DestroyProbe(pr); err != nil {
		t.Fatal(err)
	}
	if _, err := r.CreateProbe("reuses the slot"); err != nil {
		t.Fatal(err)
	}
	if err := r.CaptureProbe(pr); !errors.Is(err, gfx.ErrInvalidHandle) {
		t.Fatalf("destroyed probe: %v", err)
	}
}

// fullPacket is a packet that exercises every built-in pass: materials,
// sun cascades, shadowed spots, point lights, a probe and a sky.
func fullPacket(r *Renderer, meshes []gfx.MeshID, n int) (*gfx.FramePacket, error) {
	p := packet(meshes, n)
	p.Sun.Shadows = true
	p.Environment.Sky = gfx.Sky{Zenith: mgl32.Vec3{0.2, 0.3, 0.8}, Horizon: mgl32.Vec3{0.8, 0.8, 0.9}, Ground: mgl32.Vec3{0.2, 0.2, 0.2}}
	mat, err := r.CreateMaterial(&gfx.MaterialDesc{Label: "metal", Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 0.8, 0.5, 1}, Metallic: 1, Roughness: 0.3}})
	if err != nil {
		return nil, err
	}
	for i := range p.Instances {
		if i%2 == 0 {
			p.Instances[i].Material = mat
		}
	}
	for i := range 10 {
		typ := gfx.LightPoint
		if i%2 == 0 {
			typ = gfx.LightSpot
		}
		p.Lights = append(p.Lights, gfx.Light{Type: typ, Position: mgl32.Vec3{float32(i), 3, 0}, Direction: mgl32.Vec3{0, -1, 0},
			Color: mgl32.Vec3{1, 0.9, 0.8}, Intensity: 5, Shadows: true})
	}
	pr, err := r.CreateProbe("room")
	if err != nil {
		return nil, err
	}
	p.Probes = []gfx.ProbePlacement{{Probe: pr, Position: mgl32.Vec3{2, 1, 0}, BoxMin: mgl32.Vec3{0, -1, -2}, BoxMax: mgl32.Vec3{5, 3, 2}}}
	return p, nil
}

// A steady-state frame with every built-in pass allocates nothing.
func TestFullFrameAllocs(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{ShadowSize: 64, ProbeSize: 16})
	defer closeAll(t, r, dev)
	m, _ := r.CreateMesh(cube())
	m2, _ := r.CreateMesh(cube())
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	p, err := fullPacket(r, []gfx.MeshID{m, m2}, 300)
	if err != nil {
		t.Fatal(err)
	}
	waitPipelines(t, r)
	for range 3 {
		if err := r.Render(p); err != nil { // grow buffers, capture
			t.Fatal(err)
		}
	}
	if s := r.Settled(0); !s.Settled {
		t.Fatalf("not settled: %+v", s)
	}
	if a := testing.AllocsPerRun(50, func() { _ = r.Render(p) }); a != 0 {
		t.Errorf("a steady-state frame with every built-in pass allocates %v times", a)
	}
	if s := r.Stats(); s.Lights.Lights == 0 || s.Lights.Shadowed == 0 || s.Pipelines.InFrame != 0 {
		t.Fatalf("stats %+v", s)
	}
}

// The capture faces follow WebGPU's cube layout: the direction a face's
// texel is rendered towards is the direction env.wgsl's face_dir (and the
// GPU's cube sampling) gives that texel.
func TestCubeFaceConvention(t *testing.T) {
	faceDir := func(face int, u, v float32) mgl32.Vec3 { // env.wgsl face_dir
		s, tt := u*2-1, v*2-1
		d := [6]mgl32.Vec3{{1, -tt, -s}, {-1, -tt, s}, {s, 1, tt}, {s, -1, -tt}, {s, -tt, 1}, {-s, -tt, -1}}
		return d[face].Normalize()
	}
	proj := cubeProj()
	for face := range 6 {
		inv := proj.Mul4(cubeFace(mgl32.Vec3{}, face)).Inv()
		for _, uv := range [][2]float32{{0.5, 0.5}, {0.1, 0.2}, {0.9, 0.3}, {0.25, 0.8}} {
			ndc := mgl32.Vec4{uv[0]*2 - 1, 1 - uv[1]*2, 0.5, 1}
			w := inv.Mul4x1(ndc)
			got := w.Vec3().Mul(1 / w[3]).Normalize()
			if want := faceDir(face, uv[0], uv[1]); got.Sub(want).Len() > 1e-4 {
				t.Errorf("face %d uv %v: renders towards %v, samples towards %v", face, uv, got, want)
			}
		}
	}
}

// Sun shadow projections are snapped to texels: moving the fitted sphere
// moves the world origin by whole texels in the map.
func TestCascadeSnapping(t *testing.T) {
	dir := mgl32.Vec3{-0.4, -1, -0.3}.Normalize()
	const size = 512
	for _, c := range []mgl32.Vec3{{0, 0, 0}, {0.013, 0, 0.007}, {3.3, 1, -2.1}} {
		vp := sunMatrix(c, dir, 10, size)
		o := vp.Mul4x1(mgl32.Vec4{0, 0, 0, 1})
		for _, v := range []float32{o[0], o[1]} {
			texels := float64(v) * size / 2
			if math.Abs(texels-math.Round(texels)) > 1e-2 {
				t.Errorf("center %v: origin at %v texels", c, texels)
			}
		}
		// Reverse-Z: the sphere's near side (towards the sun) is deeper.
		near := vp.Mul4x1(c.Sub(dir.Mul(9)).Vec4(1))
		far := vp.Mul4x1(c.Add(dir.Mul(9)).Vec4(1))
		if !(near[2] > far[2] && far[2] > 0 && near[2] < 1) {
			t.Errorf("depths near %v far %v", near[2], far[2])
		}
	}
	// A spot light's matrix maps its range to reverse-Z 1..0.
	l := gfx.Light{Type: gfx.LightSpot, Position: mgl32.Vec3{0, 5, 0}, Direction: mgl32.Vec3{0, -1, 0}, Range: 10}
	vp, a, b, _ := perspectiveShadow(&l, mgl32.Vec3{0, -1, 0}, 1)
	at := func(y float32) float32 { q := vp.Mul4x1(mgl32.Vec4{0, y, 0, 1}); return q[2] / q[3] }
	if d := at(5 - spotNear); math.Abs(float64(d-1)) > 1e-3 {
		t.Errorf("near plane depth %v", d)
	}
	if d := at(-5); math.Abs(float64(d)) > 1e-3 {
		t.Errorf("range depth %v", d)
	}
	// The shader turns depth back into distance for soft shadows.
	for _, y := range []float32{4, 1, -3} {
		if d := b / (at(y) + a); math.Abs(float64(d-(5-y))) > 1e-3 {
			t.Errorf("distance at y=%v from depth: %v, want %v", y, d, 5-y)
		}
	}
}

func TestF16AndBRDF(t *testing.T) {
	for _, c := range []struct {
		v float32
		h uint16
	}{{0, 0}, {1, 0x3c00}, {-2, 0xc000}, {0.5, 0x3800}, {65504, 0x7bff}, {1e6, 0x7c00}, {5.9604645e-08, 1}} {
		if got := ibl.F16(c.v); got != c.h {
			t.Errorf("f16(%v) = %#x, want %#x", c.v, got, c.h)
		}
	}
	tab := ibl.BRDFTable(16)
	half := func(o int) float64 {
		h := uint16(tab[o]) | uint16(tab[o+1])<<8
		return float64(math.Ldexp(1+float64(h&0x3ff)/1024, int(h>>10&31)-15))
	}
	for i := 0; i < len(tab); i += 8 {
		a, b := half(i), half(i+2)
		if a < 0 || b < 0 || a+b > 1.05 {
			t.Fatalf("texel %d: scale %v bias %v", i/8, a, b)
		}
	}
	// Smooth and head-on reflects almost all of F0: scale near 1.
	if a := half(15 * 8); a < 0.9 {
		t.Errorf("smooth head-on scale %v", a)
	}
}

func (r *Renderer) mustMaterial(id gfx.MaterialID) *material {
	m, ok := r.material(id)
	if !ok {
		panic("no material")
	}
	return m
}
