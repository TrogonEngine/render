package render

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

// Count device calls rather than relying on the driver's disk cache or timing.
func TestBuiltinModuleReuse(t *testing.T) {
	sources := make(map[string]int)
	r, dev := newRenderer(t, null.Config{RejectShader: func(wgsl string) error {
		sources[wgsl]++
		return nil
	}}, Config{})
	defer closeAll(t, r, dev)
	clear(sources)
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	var created, variants, size int
	for source, n := range sources {
		size += len(source)
		created += n
	}
	for _, p := range r.cache.programs {
		variants += len(p.variants)
	}
	stats := r.Pipelines().Stats()
	t.Logf("%d pipelines, %d named variants, %d distinct sources, %d module creations, %d WGSL bytes", stats.Pipelines, variants, len(sources), created, size)
	if created != len(sources) || created >= variants || stats.Pipelines != len(r.BuiltinKeys()) {
		t.Fatal("expected one module per distinct source and all requested pipelines")
	}
}

// Changing one entry point must not invalidate another program's module.
// An authored replacement must also remain independent when its text matches.
func TestSharedModuleReload(t *testing.T) {
	dev := null.New(null.Config{})
	c := newPipelineCache(dev, quietLogger(), 0, nil)
	defer func() {
		if err := errors.Join(c.close(), dev.Close()); err != nil {
			t.Error(err)
		}
	}()
	const text = "@vertex fn first() {}\n@vertex fn second() {}\n"
	for _, name := range []string{"first", "second"} {
		if err := c.registerBuiltin(&gfx.ShaderProgram{Name: name, WGSL: text, VertexEntry: name}); err != nil {
			t.Fatal(err)
		}
		if _, err := c.Get(gfx.PipelineKey{Shader: name}); err != nil {
			t.Fatal(err)
		}
	}
	shared := c.programs["first"].variants[0]
	if shared != c.programs["second"].variants[0] {
		t.Fatal("expected shared shader")
	}
	var retired []gfx.ShaderID
	retire := func(res gfx.Resource) {
		if res.Kind == gfx.KindShader {
			retired = append(retired, gfx.ShaderID(res.ID))
		}
		if err := dev.Release(res); err != nil {
			t.Error(err)
		}
	}
	if err := c.reload("first", text, retire); err != nil {
		t.Fatal(err)
	}
	if len(retired) != 0 || c.programs["first"].variants[0] == shared {
		t.Fatal("replacement still shares or retired the live module")
	}
	if _, err := c.Get(gfx.PipelineKey{Shader: "second", ColorFormat: gfx.FormatRGBA8Unorm}); err != nil {
		t.Fatal(err)
	}
	if err := c.reload("second", text, retire); err != nil {
		t.Fatal(err)
	}
	if len(retired) != 1 || retired[0] != shared {
		t.Fatalf("retired %v, want only %v", retired, shared)
	}
}

// The background worker and Prewarm can ask for the same variant at
// once. Keep the first compile open until all three requests have joined.
func TestConcurrentBuiltinModules(t *testing.T) {
	started := make(chan struct{})
	finish := make(chan struct{})
	var calls atomic.Int32
	dev := null.New(null.Config{RejectShader: func(string) error {
		if calls.Add(1) == 1 {
			close(started)
		}
		<-finish
		return nil
	}})
	c := newPipelineCache(dev, quietLogger(), 0, nil)
	defer func() {
		if err := errors.Join(c.close(), dev.Close()); err != nil {
			t.Error(err)
		}
	}()
	const source = "@vertex fn main() {}\n"
	first, second := gfx.PipelineKey{Shader: "first"}, gfx.PipelineKey{Shader: "second"}
	for _, k := range []gfx.PipelineKey{first, second} {
		if err := c.registerBuiltin(&gfx.ShaderProgram{Name: k.Shader, WGSL: source, VertexEntry: "main"}); err != nil {
			t.Fatal(err)
		}
	}
	c.Request(first)
	release := sync.OnceFunc(func() { close(finish) })
	defer release()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("background compiler never started")
	}
	var requests sync.WaitGroup
	for _, key := range []gfx.PipelineKey{first, second} {
		requests.Go(func() {
			if _, err := c.Get(key); err != nil {
				t.Error(err)
			}
		})
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		c.mu.Lock()
		var refs int
		if m := c.modules[source]; m != nil {
			refs = m.refs
		}
		c.mu.Unlock()
		if refs == 3 {
			break
		}
		if time.Now().After(deadline) {
			t.Errorf("only %d callers joined the shared build", refs)
			break
		}
		time.Sleep(time.Millisecond)
	}
	release()
	requests.Wait()
	waitSettled(t, c)
	if calls.Load() != 1 || c.Stats().Pipelines != 2 {
		t.Fatalf("compiled %d modules for %d pipelines", calls.Load(), c.Stats().Pipelines)
	}
}

func TestRetryBuiltinModule(t *testing.T) {
	var calls int
	dev := null.New(null.Config{RejectShader: func(string) error {
		calls++
		if calls == 1 {
			return errors.New("temporary compiler error")
		}
		return nil
	}})
	c := newPipelineCache(dev, quietLogger(), 0, nil)
	defer func() {
		if err := errors.Join(c.close(), dev.Close()); err != nil {
			t.Error(err)
		}
	}()
	p := gfx.ShaderProgram{Name: "retry", WGSL: "@vertex fn main() {}", VertexEntry: "main"}
	if err := c.registerBuiltin(&p); err != nil {
		t.Fatal(err)
	}
	key := gfx.PipelineKey{Shader: p.Name}
	if err := c.Prewarm(key); err == nil {
		t.Fatal("expected compile failure")
	}
	if err := c.Prewarm(key); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("%d attempts, want two", calls)
	}
}

// A synchronous build can finish after close has already drained the cache.
func TestCloseDuringBuiltinCompile(t *testing.T) {
	var c *pipelineCache
	dev := null.New(null.Config{RejectShader: func(string) error { return c.close() }})
	c = newPipelineCache(dev, quietLogger(), 0, nil)
	if err := c.registerBuiltin(&gfx.ShaderProgram{Name: "closing", WGSL: "@vertex fn main() {}"}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Get(gfx.PipelineKey{Shader: "closing"}); !errors.Is(err, gfx.ErrClosed) {
		t.Errorf("got %v, want ErrClosed", err)
	}
	if err := dev.Close(); err != nil {
		t.Error(err)
	}
	if len(c.modules) != 0 || len(c.moduleSources) != 0 || c.Stats().Failed != 0 {
		t.Fatal("closed cache retained a shader or counted a failure")
	}
}
