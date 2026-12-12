package render

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

// A background shader reload (§6 shader hot reload, §15.18) compiles on
// the builder while frames keep drawing with the old pipeline, and swaps
// in at the start of the first frame after it is built: no frame waits on
// the compile, and none compiles a pipeline. A bad reload keeps the last
// good pipeline and reports the line; a fix after it applies.
func TestBackgroundShaderReload(t *testing.T) {
	const compile = 300 * time.Millisecond
	r, dev := newRenderer(t, null.Config{RejectShader: func(src string) error {
		if strings.Contains(src, "SLOW") {
			time.Sleep(compile)
		}
		return badShader(src)
	}}, Config{})
	defer closeAll(t, r, dev)
	m, _ := r.CreateMesh(cube())
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	if err := r.RegisterShader(r.MaterialProgram("test.hot", customShader)); err != nil {
		t.Fatal(err)
	}
	mat, err := r.CreateMaterial(&gfx.MaterialDesc{Label: "hot", Shader: "test.hot"})
	if err != nil {
		t.Fatal(err)
	}
	waitPipelines(t, r)
	p := packet([]gfx.MeshID{m}, 1)
	p.Instances[0].Material = mat
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	key := r.mustMaterial(mat).lit
	old, _ := r.cache.Lookup(key)
	inFrame := r.Stats().Pipelines.InFrame

	// reload requests a reload and draws frames until it is done: it
	// returns the pipeline drawn after it, and the longest frame.
	frames := 0
	reload := func(src string) (gfx.ShaderReload, gfx.PipelineID, time.Duration) {
		t.Helper()
		t0 := time.Now()
		if err := r.RequestShaderReload("test.hot", src); err != nil {
			t.Fatal(err)
		}
		if d := time.Since(t0); d > compile/2 {
			t.Fatalf("RequestShaderReload took %v: it compiled on the caller", d)
		}
		var longest time.Duration
		frames = 0
		for {
			f := time.Now()
			if err := r.Render(p); err != nil {
				t.Fatal(err)
			}
			longest = max(longest, time.Since(f))
			frames++
			if st := r.ShaderReload("test.hot"); st.Done == st.Requested {
				id, _ := r.cache.Lookup(key)
				if !drew(dev.LastSubmit(), id) {
					t.Fatal("the frame after the reload did not draw with the material's pipeline")
				}
				return st, id, longest
			}
			if time.Since(t0) > 10*time.Second {
				t.Fatalf("reload not done: %+v", r.ShaderReload("test.hot"))
			}
			time.Sleep(time.Millisecond)
		}
	}

	// A good reload whose compile is slow: frames keep coming with the old
	// pipeline, and the new one replaces it.
	slow := strings.Replace(customShader, "return material.base_color;", "return material.base_color; // SLOW", 1)
	st, now, longest := reload(slow)
	if st.Err != nil || st.Requested != 1 || now == old || now == 0 {
		t.Fatalf("after a good reload: %+v, pipeline %v (was %v)", st, now, old)
	}
	if longest > compile/2 || frames < 10 {
		t.Errorf("%d frames, the longest %v, while the shader compiled for %v: a frame waited on the compile", frames, longest, compile)
	}
	if s := r.Stats(); s.Pipelines.InFrame != inFrame || s.Shaders.BackgroundReloads != 1 || s.Shaders.Reloads != 1 {
		t.Errorf("stats after a background reload: pipelines %+v, shaders %+v", s.Pipelines, s.Shaders)
	}

	// A bad one keeps the pipeline and names the line.
	bad := strings.Replace(customShader, "material.base_color;", "BAD;", 1)
	st, after, _ := reload(bad)
	var se *gfx.ShaderError
	if !errors.As(st.Err, &se) || se.File != "test.hot" || se.Line != 6 || after != now {
		t.Fatalf("bad reload: %+v (shader error %+v); pipeline %v, was %v", st, se, after, now)
	}
	if s := r.Stats().Shaders; s.ReloadFailures != 1 || s.Reloads != 1 {
		t.Errorf("shader stats after a bad reload: %+v", s)
	}

	// Two requests before a frame: the second replaces the first if it had
	// not started, and only the latest is applied either way.
	if err := r.RequestShaderReload("test.hot", slow); err != nil {
		t.Fatal(err)
	}
	st, fixed, _ := reload(customShader + "\n// fixed\n")
	if st.Err != nil || st.Done != 4 || fixed == now {
		t.Fatalf("fix after a bad reload: %+v, pipeline %v", st, fixed)
	}
	if !strings.Contains(r.cache.programs["test.hot"].src.WGSL, "// fixed") {
		t.Fatal("the latest request is not the source in use")
	}

	// Unknown programs fail at once; settling waits for reloads.
	if err := r.RequestShaderReload("nope", "x"); !errors.Is(err, gfx.ErrUnknownShader) {
		t.Fatalf("unknown program: %v", err)
	}
	if err := r.RequestShaderReload("test.hot", slow); err != nil {
		t.Fatal(err)
	}
	if s := r.Settled(0); s.Settled || s.PendingPipelines == 0 {
		t.Fatalf("settled while a reload builds: %+v", s)
	}
	reload(customShader)
}

// A reload built against a program that a synchronous reload changed
// meanwhile is not applied stale: it is built again from the new state.
func TestBackgroundShaderReloadStale(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, dev)
	if err := r.RegisterShader(r.MaterialProgram("test.hot", customShader)); err != nil {
		t.Fatal(err)
	}
	gate := make(chan struct{})
	r.cache.mu.Lock()
	r.cache.gate = gate
	r.cache.mu.Unlock()
	if err := r.RequestShaderReload("test.hot", customShader+"// async\n"); err != nil {
		t.Fatal(err)
	}
	close(gate) // let the build run, then change the program under it
	deadline := time.Now().Add(10 * time.Second)
	for {
		r.cache.mu.Lock()
		n := len(r.cache.staged)
		r.cache.mu.Unlock()
		if n > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the background reload was not built")
		}
		time.Sleep(time.Millisecond)
	}
	if err := r.ReloadShader("test.hot", customShader+"// sync\n"); err != nil {
		t.Fatal(err)
	}
	for st := r.ShaderReload("test.hot"); st.Done != st.Requested; st = r.ShaderReload("test.hot") {
		if err := r.ApplyShaderReloads(); err != nil {
			t.Fatal(err)
		}
		if time.Now().After(deadline) {
			t.Fatalf("stale reload never done: %+v", st)
		}
		time.Sleep(time.Millisecond)
	}
	if st := r.ShaderReload("test.hot"); st.Err != nil {
		t.Fatal(st.Err)
	}
	if !strings.Contains(r.cache.programs["test.hot"].src.WGSL, "// async") {
		t.Fatal("the background reload, requested last, is not the source in use")
	}
}
