package render

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math/bits"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/trogonengine/core"
	"github.com/trogonengine/core/contracts/gfx"
)

// errReloaded says a program was reloaded while a variant was compiled
// from its old source; the build starts again.
var errReloaded = errors.New("reloaded during the build")

// DefaultMaxVariants caps the feature permutations of one shader (§6: cap
// the permutation count).
const DefaultMaxVariants = 64

// The module cache retains all 32 public material bits. Shaders using
// the built-in coverage switch also get a distinct 4x variant.
type moduleKey uint64

const msaaModule moduleKey = 1 << 32
const coverageSwitch = "TROGON_SAMPLE_COVERAGE"

// extraModule is the variant that defines extraSwitch: vertex layout 1
// of a program whose source tests it.
const extraModule moduleKey = 1 << 33

func (c *pipelineCache) shaderModule(src *gfx.ShaderProgram, k gfx.PipelineKey) moduleKey {
	m := moduleKey(k.Features)
	if c.sampleCoverage && k.SampleCount == 4 && strings.Contains(src.WGSL, coverageSwitch) {
		m |= msaaModule
	}
	if k.VertexLayout == 1 && strings.Contains(src.WGSL, extraSwitch) {
		m |= extraModule
	}
	if k.Lighting == 1 && strings.Contains(src.WGSL, lightSwitch) {
		m |= lightModule
	}
	return m
}

// program is a registered shader program and its compiled variants.
type program struct {
	shape    *shapeLayouts              // immutable after registration, nil for regular programs
	src      gfx.ShaderProgram          // WGSL with includes expanded
	where    source                     // line map of src.WGSL
	variants map[moduleKey]gfx.ShaderID // feature mask -> module
	gen      int                        // bumped by each reload

	lightExtras bool // the source tests lightSwitch
}

// pipelineCache implements [gfx.PipelineCache]. Pipelines are built by
// Prewarm (caller's goroutine, outside frames), by a background task after
// Request, or by Get on a miss. A build inside a frame is counted and
// logged: on Metal one costs about 50 ms (S0).
type pipelineCache struct {
	dev            gfx.Device
	log            *slog.Logger
	maxVariants    int
	sampleCoverage bool
	include        IncludeFunc
	inFrame        atomic.Bool

	mu            sync.Mutex
	programs      map[string]*program
	modules       map[string]*builtinModule
	moduleSources map[gfx.ShaderID]string
	pipes         map[gfx.PipelineKey]gfx.PipelineID
	failed        map[gfx.PipelineKey]error
	pending       map[gfx.PipelineKey]struct{}
	queue         []gfx.PipelineKey
	stats         gfx.PipelineStats
	closed        bool

	// Background shader reloads: queued, being built (reloading), and
	// built and waiting for the renderer's safe point.
	reloads     []reloadJob
	reloading   int
	staged      []stagedReload
	reloadState map[string]*gfx.ShaderReload

	wake  chan struct{}
	done  chan struct{}
	gate  chan struct{}   // tests: the builder waits for it before each build
	tasks *core.TaskGroup // runs the builder; nil until the first Request
}

var _ gfx.PipelineCache = (*pipelineCache)(nil)

func newPipelineCache(dev gfx.Device, log *slog.Logger, maxVariants int, include IncludeFunc) *pipelineCache {
	if maxVariants <= 0 {
		maxVariants = DefaultMaxVariants
	}
	return &pipelineCache{
		dev: dev, log: log, maxVariants: maxVariants, include: include,
		programs:      make(map[string]*program),
		modules:       make(map[string]*builtinModule),
		moduleSources: make(map[gfx.ShaderID]string),
		pipes:         make(map[gfx.PipelineKey]gfx.PipelineID),
		failed:        make(map[gfx.PipelineKey]error),
		pending:       make(map[gfx.PipelineKey]struct{}),
		reloadState:   make(map[string]*gfx.ShaderReload),
		wake:          make(chan struct{}, 1),
		done:          make(chan struct{}),
	}
}

func (c *pipelineCache) register(p *gfx.ShaderProgram) error {
	return c.registerProgram(p, false, nil)
}

func (c *pipelineCache) registerBuiltin(p *gfx.ShaderProgram) error {
	return c.registerProgram(p, true, nil)
}

func (c *pipelineCache) registerProgram(p *gfx.ShaderProgram, builtin bool, shape *shapeLayouts) error {
	switch {
	case p.Name == "":
		return errors.New("render: shader program has no name")
	case len(p.Features) > 32:
		return fmt.Errorf("render: shader %q: %d feature keys, at most 32", p.Name, len(p.Features))
	case slices.Contains(p.Features, coverageSwitch):
		return fmt.Errorf("render: shader %q: %s is reserved for sample coverage", p.Name, coverageSwitch)
	case slices.Contains(p.Features, extraSwitch):
		return fmt.Errorf("render: shader %q: %s is reserved for vertex layout 1", p.Name, extraSwitch)
	case slices.Contains(p.Features, lightSwitch):
		return fmt.Errorf("render: shader %q: %s is reserved for the extra lighting", p.Name, lightSwitch)
	case len(p.VertexLayouts) > 256:
		return fmt.Errorf("render: shader %q: too many vertex layouts", p.Name)
	}
	include := c.include
	if builtin {
		include = nil // Native modules must be entirely from embedded sources.
	}
	where, err := shape.expand(p.Name, p.WGSL, include)
	where.builtin = builtin
	if err != nil {
		return fmt.Errorf("render: shader %q: %w", p.Name, err)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, dup := c.programs[p.Name]; dup {
		return fmt.Errorf("render: shader %q registered twice", p.Name)
	}
	src := *p
	src.WGSL = where.text
	src.Features = append([]string(nil), p.Features...)
	src.BindGroupLayouts = append([]gfx.BindGroupLayoutID(nil), p.BindGroupLayouts...)
	src.VertexLayouts = append([][]gfx.VertexBufferLayout(nil), p.VertexLayouts...)
	c.programs[p.Name] = &program{shape: shape, src: src, where: where, variants: make(map[moduleKey]gfx.ShaderID), lightExtras: strings.Contains(src.WGSL, lightSwitch)}
	return nil
}

// has reports whether a program of that name is registered.
func (c *pipelineCache) has(name string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.programs[name] != nil
}

// features returns the feature mask of names for a program, or an error
// naming the first unknown one.
func (c *pipelineCache) features(shader string, names []string) (uint32, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	p, ok := c.programs[shader]
	if !ok {
		return 0, fmt.Errorf("%w: %q", gfx.ErrUnknownShader, shader)
	}
	var mask uint32
	for _, n := range names {
		i := slices.Index(p.src.Features, n)
		if i < 0 || p.shape != nil && i >= len(p.src.Features)-2 {
			return 0, fmt.Errorf("render: shader %q has no feature %q", shader, n)
		}
		mask |= 1 << i
	}
	return mask, nil
}

// pipeState is what the cache knows about a key.
type pipeState uint8

const (
	pipeMissing pipeState = iota // never asked for
	pipeReady
	pipePending // queued or building in the background
	pipeFailed
)

// state returns the pipeline for key if it is built, and what is known
// about it otherwise. It never builds.
func (c *pipelineCache) state(key gfx.PipelineKey) (gfx.PipelineID, pipeState) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if id, ok := c.pipes[key]; ok {
		c.stats.Hits++
		return id, pipeReady
	}
	if _, ok := c.pending[key]; ok {
		return 0, pipePending
	}
	if _, ok := c.failed[key]; ok {
		return 0, pipeFailed
	}
	return 0, pipeMissing
}

// pendingCount returns the number of keys queued or building, counting
// each background shader reload not yet applied as one.
func (c *pipelineCache) pendingCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.pending) + len(c.reloads) + c.reloading + len(c.staged)
}

// Lookup implements [gfx.PipelineCache].
func (c *pipelineCache) Lookup(key gfx.PipelineKey) (gfx.PipelineID, bool) {
	c.mu.Lock()
	id, ok := c.pipes[key]
	if ok {
		c.stats.Hits++
	} else {
		c.stats.Misses++
	}
	c.mu.Unlock()
	return id, ok
}

// Get implements [gfx.PipelineCache].
func (c *pipelineCache) Get(key gfx.PipelineKey) (gfx.PipelineID, error) {
	c.mu.Lock()
	if id, ok := c.pipes[key]; ok {
		c.stats.Hits++
		c.mu.Unlock()
		return id, nil
	}
	c.stats.Misses++
	if err, ok := c.failed[key]; ok {
		c.mu.Unlock()
		return 0, err
	}
	c.mu.Unlock()
	inFrame := c.inFrame.Load()
	if inFrame {
		c.log.Warn("render: pipeline compiled inside a frame; prewarm it", "shader", key.Shader, "features", key.Features)
	}
	return c.build(key, buildSync(inFrame))
}

// Prewarm implements [gfx.PipelineCache].
func (c *pipelineCache) Prewarm(keys ...gfx.PipelineKey) error {
	var errs []error
	for _, k := range keys {
		if _, ok := c.peek(k); ok {
			continue
		}
		c.unqueue(k)
		if _, err := c.build(k, buildSync(c.inFrame.Load())); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// unqueue takes a key off the background builder's queue if it has not
// started on it: the caller builds it instead.
func (c *pipelineCache) unqueue(key gfx.PipelineKey) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if i := slices.Index(c.queue, key); i >= 0 {
		c.queue = slices.Delete(c.queue, i, i+1)
		delete(c.pending, key)
	}
}

func (c *pipelineCache) peek(key gfx.PipelineKey) (gfx.PipelineID, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	id, ok := c.pipes[key]
	return id, ok
}

// Request implements [gfx.PipelineCache].
func (c *pipelineCache) Request(keys ...gfx.PipelineKey) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	added := false
	for _, k := range keys {
		if _, ok := c.pipes[k]; ok {
			continue
		}
		if _, ok := c.pending[k]; ok {
			continue
		}
		if _, ok := c.failed[k]; ok {
			continue
		}
		c.pending[k] = struct{}{}
		c.queue = append(c.queue, k)
		added = true
	}
	if added {
		c.startWorkerLocked()
	}
	c.mu.Unlock()
	if added {
		c.wakeWorker()
	}
}

// startWorkerLocked starts the background builder on first use. c.mu is
// held.
func (c *pipelineCache) startWorkerLocked() {
	if c.tasks != nil {
		return
	}
	c.tasks = core.NewTaskGroup(context.Background(), "render.pipelines", func(e *core.TaskError) {
		c.log.Error("render: pipeline builder failed", "err", e)
	})
	_ = c.tasks.Go("build", func(context.Context) error {
		c.worker()
		return nil
	}) // cannot fail: the group was just made
}

// wakeWorker tells the builder there is work. The channel holds one
// wake-up; a full channel already has one queued (drop-newest).
func (c *pipelineCache) wakeWorker() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

// worker is the background builder. Shader reloads go first: someone is
// waiting to see them.
func (c *pipelineCache) worker() {
	for {
		c.mu.Lock()
		if c.closed {
			c.mu.Unlock()
			return
		}
		if len(c.reloads) > 0 {
			j := c.reloads[0]
			c.reloads = c.reloads[1:]
			c.reloading++
			gate := c.gate
			c.mu.Unlock()
			if gate != nil {
				select {
				case <-gate:
				case <-c.done:
					c.mu.Lock()
					c.reloading--
					c.mu.Unlock()
					return
				}
			}
			b, err := c.prepareReload(j.name, j.wgsl)
			c.mu.Lock()
			c.reloading--
			if c.closed {
				c.mu.Unlock()
				if b != nil {
					b.release(c.dev)
				}
				return
			}
			c.staged = append(c.staged, stagedReload{job: j, b: b, err: err})
			c.mu.Unlock()
			continue
		}
		if len(c.queue) == 0 {
			c.mu.Unlock()
			select {
			case <-c.wake:
				continue
			case <-c.done:
				return
			}
		}
		k := c.queue[0]
		c.queue = c.queue[1:]
		gate := c.gate
		c.mu.Unlock()
		if gate != nil {
			select {
			case <-gate:
			case <-c.done:
				return
			}
		}
		_, _ = c.build(k, buildBackground) // failures are recorded and logged
	}
}

// Settled implements [gfx.PipelineCache].
func (c *pipelineCache) Settled() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.pending) == 0
}

// Stats implements [gfx.PipelineCache].
func (c *pipelineCache) Stats() gfx.PipelineStats {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.stats
	s.Pipelines = len(c.pipes)
	s.Pending = len(c.pending)
	return s
}

type buildKind uint8

const (
	buildPrewarm buildKind = iota
	buildInFrame
	buildBackground
)

func buildSync(inFrame bool) buildKind {
	if inFrame {
		return buildInFrame
	}
	return buildPrewarm
}

// build compiles key. Device calls run without the lock held, so a slow
// compile on the background goroutine does not block lookups.
func (c *pipelineCache) build(key gfx.PipelineKey, kind buildKind) (id gfx.PipelineID, err error) {
	start := time.Now()
	defer func() {
		c.mu.Lock()
		delete(c.pending, key)
		if c.closed && errors.Is(err, gfx.ErrClosed) { // shutdown is not a shader failure
			c.mu.Unlock()
			return
		}
		if err != nil {
			c.failed[key] = err
			c.stats.Failed++
		}
		c.mu.Unlock()
		if err != nil {
			c.log.Error("render: pipeline build failed", "shader", key.Shader, "features", key.Features, "err", err)
		} else {
			c.log.Debug("render: pipeline built", "shader", key.Shader, "features", key.Features,
				"kind", kind, "took", time.Since(start))
		}
	}()

	for attempt := 0; ; attempt++ {
		desc, gen, err := c.describe(key)
		if errors.Is(err, errReloaded) && attempt < 3 {
			continue
		}
		if err != nil {
			return 0, err
		}
		id, err = c.dev.CreatePipeline(desc)
		if err != nil {
			return 0, fmt.Errorf("render: pipeline %s: %w", key.Shader, err)
		}
		c.mu.Lock()
		if p := c.programs[key.Shader]; p != nil && p.gen != gen && attempt < 3 {
			// The program was reloaded while this was built from the old
			// source: build it again from the new one.
			c.mu.Unlock()
			_ = c.dev.Release(id.Resource())
			continue
		}
		break
	}
	if old, ok := c.pipes[key]; ok { // built twice concurrently: keep the first
		c.mu.Unlock()
		_ = c.dev.Release(id.Resource())
		return old, nil
	}
	if c.closed {
		c.mu.Unlock()
		_ = c.dev.Release(id.Resource())
		return 0, gfx.ErrClosed
	}
	c.pipes[key] = id
	switch kind {
	case buildPrewarm:
		c.stats.Prewarmed++
	case buildInFrame:
		c.stats.InFrame++
	case buildBackground:
		c.stats.Background++
	}
	c.mu.Unlock()
	return id, nil
}

// describe turns a key into a pipeline descriptor, compiling the shader
// variant if needed.
func (c *pipelineCache) describe(key gfx.PipelineKey) (*gfx.PipelineDesc, int, error) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil, 0, gfx.ErrClosed
	}
	p, ok := c.programs[key.Shader]
	if !ok {
		c.mu.Unlock()
		return nil, 0, fmt.Errorf("%w: %q", gfx.ErrUnknownShader, key.Shader)
	}
	// A morph material selects its layout from the shape bits, and the
	// caller only whether the mesh has the extra attributes.
	if key.VertexLayout != 0 && (p.shape != nil && key.VertexLayout > 1 || p.shape == nil && int(key.VertexLayout) >= len(p.src.VertexLayouts)) {
		c.mu.Unlock()
		return nil, 0, fmt.Errorf("render: shader %q has no vertex layout %d", key.Shader, key.VertexLayout)
	}
	if extra := key.Features >> len(p.src.Features); extra != 0 {
		c.mu.Unlock()
		return nil, 0, fmt.Errorf("render: shader %q: feature bits %#x are not defined", key.Shader, key.Features)
	}
	variant := c.shaderModule(&p.src, key)
	mod, ok := p.variants[variant]
	if !ok && len(p.variants) >= c.maxVariants {
		c.mu.Unlock()
		return nil, 0, fmt.Errorf("%w: %q has %d variants already (cap %d)", gfx.ErrTooManyVariants, key.Shader, len(p.variants), c.maxVariants)
	}
	src, where, gen := p.src, p.where, p.gen
	c.mu.Unlock()

	if !ok {
		m, err := c.compile(key.Shader, &src, &where, variant)
		if err != nil {
			return nil, gen, err
		}
		c.mu.Lock()
		if prev, dup := p.variants[variant]; c.closed || dup || p.gen != gen {
			closed := c.closed
			release := c.dropModuleLocked(m)
			c.mu.Unlock()
			if release {
				_ = c.dev.Release(m.Resource())
			}
			if closed {
				return nil, gen, gfx.ErrClosed
			}
			if !dup {
				return nil, gen, fmt.Errorf("render: shader %q: %w", key.Shader, errReloaded)
			}
			m = prev
		} else if len(p.variants) >= c.maxVariants {
			// A different permutation may have finished while we compiled.
			release := c.dropModuleLocked(m)
			c.mu.Unlock()
			if release {
				_ = c.dev.Release(m.Resource())
			}
			return nil, gen, fmt.Errorf("%w: %q reached cap %d", gfx.ErrTooManyVariants, key.Shader, c.maxVariants)
		} else {
			p.variants[variant] = m
			c.mu.Unlock()
		}
		mod = m
	}

	return pipelineDesc(&src, p.shape, key, mod), gen, nil
}

// compile preprocesses one variant of a program and creates its module.
// Errors name the source file and line.
func (c *pipelineCache) compile(name string, src *gfx.ShaderProgram, where *source, variant moduleKey) (gfx.ShaderID, error) {
	features := uint32(variant)
	wgsl, err := preprocess(src.WGSL, func(n string) bool {
		switch n {
		case coverageSwitch:
			return variant&msaaModule != 0
		case extraSwitch:
			return variant&extraModule != 0
		case lightSwitch:
			return variant&lightModule != 0
		}
		i := slices.Index(src.Features, n)
		return i >= 0 && features&(1<<i) != 0
	})
	if err != nil {
		return 0, fmt.Errorf("render: shader %q: %w", name, where.locate(err))
	}
	label := variantLabel(name, features)
	if variant&msaaModule != 0 {
		label += ".msaa4x"
	}
	if variant&extraModule != 0 {
		label += ".extra"
	}
	if variant&lightModule != 0 {
		label += ".lights"
	}
	desc := &gfx.ShaderDesc{Label: label, WGSL: wgsl}
	var m gfx.ShaderID
	if where.builtin {
		m, err = c.compileBuiltin(desc)
	} else {
		m, err = c.dev.CreateShader(desc)
	}
	if err != nil {
		return 0, fmt.Errorf("render: shader %q: %w", name, where.locate(err))
	}
	return m, nil
}

func pipelineDesc(src *gfx.ShaderProgram, shape *shapeLayouts, key gfx.PipelineKey, mod gfx.ShaderID) *gfx.PipelineDesc {
	label := variantLabel(key.Shader, key.Features)
	if key.VertexLayout != 0 {
		label += fmt.Sprintf(".layout%d", key.VertexLayout)
	}
	groups := src.BindGroupLayouts
	if shape != nil {
		bits := uint8(key.Features >> (len(src.Features) - 2))
		groups = shape.groups[bits]
		key.VertexLayout = bits + 4*key.VertexLayout
	}
	var vl []gfx.VertexBufferLayout
	if len(src.VertexLayouts) > 0 {
		vl = src.VertexLayouts[key.VertexLayout]
	}
	return &gfx.PipelineDesc{
		Label:            label,
		Shader:           mod,
		VertexEntry:      src.VertexEntry,
		FragmentEntry:    src.FragmentEntry,
		BindGroupLayouts: groups,
		VertexBuffers:    vl,
		Topology:         key.Topology,
		Cull:             key.Cull,
		Depth:            key.Depth,
		ColorFormat:      key.ColorFormat,
		Blend:            key.Blend,
		SampleCount:      uint32(max(key.SampleCount, 1)),
		ShadingRate:      key.ShadingRate,
	}
}

// reload replaces a program's WGSL. Every variant and pipeline built from
// it is built again from the new source first; if any fails, nothing
// changes and the error, with the file and line, is returned. On success
// the new ones replace the old, which are handed to retire (the GPU may
// still use them), and keys that had failed are queued to build again.
func (c *pipelineCache) reload(name, wgsl string, retire func(gfx.Resource)) error {
	b, err := c.prepareReload(name, wgsl)
	if err != nil {
		return err
	}
	return c.commitReload(b, retire)
}

// reloadBuild is a program's new source with every variant and pipeline
// in use built from it, not yet in use.
type reloadBuild struct {
	name  string
	p     *program
	gen   int // the program's generation it was built against
	src   gfx.ShaderProgram
	where source
	mods  map[moduleKey]gfx.ShaderID
	pipes map[gfx.PipelineKey]gfx.PipelineID
}

func (b *reloadBuild) release(dev gfx.Device) {
	for _, m := range b.mods {
		_ = dev.Release(m.Resource())
	}
	for _, id := range b.pipes {
		_ = dev.Release(id.Resource())
	}
}

// errStaleReload says the program changed while a reload was built from
// its old state: the reload is built again.
var errStaleReload = errors.New("render: the program changed while its reload was built")

// prepareReload compiles a program's new WGSL: every variant and pipeline
// built from the old one. It changes nothing; the device calls run without
// the lock held, so it can run on the background builder.
func (c *pipelineCache) prepareReload(name, wgsl string) (*reloadBuild, error) {
	c.mu.Lock()
	p, ok := c.programs[name]
	c.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("%w: %q", gfx.ErrUnknownShader, name)
	}
	where, err := p.shape.expand(name, wgsl, c.include)
	if err != nil {
		return nil, fmt.Errorf("render: reload %q: %w", name, err)
	}
	if err := checkHostLayouts(name, where.text); err != nil {
		return nil, fmt.Errorf("render: reload %q: %w", name, err)
	}
	c.mu.Lock()
	b := &reloadBuild{name: name, p: p, gen: p.gen, src: p.src, where: where}
	b.src.WGSL = where.text
	// Adding the switch can split one module in two. Removing it merges
	// them. Derive variants from the new source and actual sample counts.
	orphan := maps.Clone(p.variants)
	var masks []moduleKey
	var keys []gfx.PipelineKey
	for k := range c.pipes {
		if k.Shader == name {
			keys = append(keys, k)
			delete(orphan, c.shaderModule(&p.src, k))
			masks = append(masks, c.shaderModule(&b.src, k))
		}
	}
	c.mu.Unlock()
	// A compiled module can also exist without a finished pipeline.
	for m := range orphan {
		if !strings.Contains(b.src.WGSL, coverageSwitch) {
			m &^= msaaModule
		}
		if !strings.Contains(b.src.WGSL, extraSwitch) {
			m &^= extraModule
		}
		if !strings.Contains(b.src.WGSL, lightSwitch) {
			m &^= lightModule
		}
		masks = append(masks, m)
	}
	slices.Sort(masks)
	masks = slices.Compact(masks)
	if len(masks) > c.maxVariants {
		return nil, fmt.Errorf("%w: reload %q requires %d variants (cap %d)", gfx.ErrTooManyVariants, name, len(masks), c.maxVariants)
	}

	b.mods = make(map[moduleKey]gfx.ShaderID, len(masks))
	b.pipes = make(map[gfx.PipelineKey]gfx.PipelineID, len(keys))
	for _, f := range masks {
		m, err := c.compile(name, &b.src, &b.where, f)
		if err != nil {
			b.release(c.dev)
			return nil, err
		}
		b.mods[f] = m
	}
	for _, k := range keys {
		id, err := c.dev.CreatePipeline(pipelineDesc(&b.src, p.shape, k, b.mods[c.shaderModule(&b.src, k)]))
		if err != nil {
			b.release(c.dev)
			return nil, fmt.Errorf("render: reload %q: pipeline: %w", name, b.where.locate(err))
		}
		b.pipes[k] = id
	}
	return b, nil
}

// commitReload puts a prepared reload in use: the program's source,
// variants and pipelines are replaced and the old ones handed to retire.
// A pipeline of the program built since the reload was prepared is built
// again from the new source, in the background, and so are keys that had
// failed. It fails with errStaleReload, releasing b, if the program was
// reloaded meanwhile.
func (c *pipelineCache) commitReload(b *reloadBuild, retire func(gfx.Resource)) error {
	c.mu.Lock()
	p := b.p
	if p.gen != b.gen || c.programs[b.name] != p || c.closed {
		c.mu.Unlock()
		b.release(c.dev)
		return errStaleReload
	}
	p.gen++
	p.src, p.where = b.src, b.where
	p.lightExtras = strings.Contains(p.src.WGSL, lightSwitch)
	for f, m := range p.variants {
		if c.dropModuleLocked(m) {
			retire(m.Resource())
		}
		delete(p.variants, f)
	}
	maps.Copy(p.variants, b.mods)
	var again []gfx.PipelineKey
	for k, id := range c.pipes {
		if k.Shader != b.name {
			continue
		}
		retire(id.Resource())
		if nid, ok := b.pipes[k]; ok {
			c.pipes[k] = nid
		} else { // built from the old source after b was prepared
			delete(c.pipes, k)
			again = append(again, k)
		}
	}
	for k, id := range b.pipes {
		if _, ok := c.pipes[k]; !ok {
			c.pipes[k] = id
		}
	}
	for k := range c.failed {
		if k.Shader == b.name {
			delete(c.failed, k)
			again = append(again, k)
		}
	}
	c.mu.Unlock()
	c.Request(again...) // built again, in the background
	return nil
}

// A shader reload queued for the background builder.
type reloadJob struct {
	name, wgsl string
	seq        uint64
}

// stagedReload is a reload the background builder finished, waiting for
// the renderer's safe point (applyReloads).
type stagedReload struct {
	job reloadJob
	b   *reloadBuild // nil if err is set
	err error
}

// requestReload queues a reload of a program for the background builder.
// A queued reload of the same program not yet started is replaced.
func (c *pipelineCache) requestReload(name, wgsl string) error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return gfx.ErrClosed
	}
	if _, ok := c.programs[name]; !ok {
		c.mu.Unlock()
		return fmt.Errorf("%w: %q", gfx.ErrUnknownShader, name)
	}
	st := c.reloadState[name]
	if st == nil {
		st = &gfx.ShaderReload{}
		c.reloadState[name] = st
	}
	st.Requested++
	j := reloadJob{name: name, wgsl: wgsl, seq: st.Requested}
	if i := slices.IndexFunc(c.reloads, func(q reloadJob) bool { return q.name == name }); i >= 0 {
		c.reloads[i] = j
	} else {
		c.reloads = append(c.reloads, j)
	}
	c.startWorkerLocked()
	c.mu.Unlock()
	c.wakeWorker()
	return nil
}

// reloadStatus returns the state of a program's background reloads.
func (c *pipelineCache) reloadStatus(name string) gfx.ShaderReload {
	c.mu.Lock()
	defer c.mu.Unlock()
	if st := c.reloadState[name]; st != nil {
		return *st
	}
	return gfx.ShaderReload{}
}

// takeStaged returns the finished background reloads, oldest first, and
// forgets them; nil (no allocation) when there are none.
func (c *pipelineCache) takeStaged() []stagedReload {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.staged) == 0 {
		return nil
	}
	s := c.staged
	c.staged = nil
	return s
}

// finishReload records that request seq of a program finished with err.
// A stale reload is queued again instead, unless a later request for the
// program is already queued or built.
func (c *pipelineCache) finishReload(j reloadJob, err error) {
	c.mu.Lock()
	st := c.reloadState[j.name]
	if errors.Is(err, errStaleReload) {
		if st != nil && st.Requested == j.seq && !c.closed {
			c.reloads = append(c.reloads, j)
			c.startWorkerLocked()
			c.mu.Unlock()
			c.wakeWorker()
			return
		}
		c.mu.Unlock()
		return
	}
	if st != nil && j.seq > st.Done {
		st.Done, st.Err = j.seq, err
	}
	c.mu.Unlock()
}

func variantLabel(name string, features uint32) string {
	if features == 0 {
		return name
	}
	return fmt.Sprintf("%s+%0*b", name, max(bits.Len32(features), 1), features)
}

// close stops the background builder and frees every pipeline and shader.
func (c *pipelineCache) close() error {
	c.mu.Lock()
	c.closed = true
	tasks := c.tasks
	c.mu.Unlock()
	close(c.done)
	var errs []error
	if tasks != nil {
		// No timeout: the builder may be inside a device call, and the
		// pipelines are released below only once it has returned.
		errs = append(errs, tasks.Shutdown(0))
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	for k, id := range c.pipes {
		errs = append(errs, c.dev.Release(id.Resource()))
		delete(c.pipes, k)
	}
	for _, p := range c.programs {
		for f, m := range p.variants {
			if c.dropModuleLocked(m) {
				errs = append(errs, c.dev.Release(m.Resource()))
			}
			delete(p.variants, f)
		}
	}
	clear(c.pending)
	c.queue = nil
	for _, st := range c.staged {
		if st.b != nil {
			st.b.release(c.dev)
		}
	}
	c.staged, c.reloads = nil, nil
	return errors.Join(errs...)
}

func (k buildKind) String() string {
	switch k {
	case buildInFrame:
		return "in-frame"
	case buildBackground:
		return "background"
	}
	return "prewarm"
}
