package scenerender

import (
	"errors"
	"fmt"
	"slices"

	"github.com/trogonengine/core/contracts/assets"
	"github.com/trogonengine/core/contracts/gfx"
)

// shaderEntry is a program bound to a WGSL asset (Config.Shaders).
type shaderEntry struct {
	program string
	guid    assets.GUID
	h       assets.Handle
	rev     uint32         // the asset revision last sent to the renderer
	src     *assets.Shader // its contents, to map error lines to files
	seq     uint64         // the background reload in flight; 0 none
	applied uint32         // the asset revision the program uses; 0 none yet
	reloads uint64         // reloads applied
	// assetErr is why the asset's latest re-bake failed (its last good
	// contents stay), and err why its latest source did not compile, with
	// the asset file and line; nil when it did.
	assetErr, err error
	assetLogged   bool
}

// ShaderStatus is the hot-reload state of a program bound in
// Config.Shaders.
type ShaderStatus struct {
	Asset assets.GUID
	// Revision is the asset revision whose source the program uses, 0
	// until one has been applied; Reloads counts those applied.
	Revision uint32
	Reloads  uint64
	// Pending is set while a source is being compiled in the background.
	Pending bool
	// Err is why the program does not use the asset's latest source: the
	// file did not bake (a bad #include), or its WGSL did not compile; the
	// message starts with the asset file and line when the compiler named
	// one. The last good shader draws meanwhile.
	Err error
}

// bindShaders requests the assets of Config.Shaders.
func (p *Plugin) bindShaders() error {
	names := make([]string, 0, len(p.cfg.Shaders))
	for n := range p.cfg.Shaders {
		names = append(names, n)
	}
	slices.Sort(names)
	for _, n := range names {
		e := &shaderEntry{program: n, guid: p.cfg.Shaders[n]}
		h, err := p.reg.Request(p.scope, e.guid, assets.KindShader)
		if err != nil {
			return fmt.Errorf("scenerender: shader %q: %w", n, err)
		}
		e.h = h
		p.shaders = append(p.shaders, e)
	}
	return nil
}

// ShaderStatus returns the hot-reload state of a program bound in
// Config.Shaders, and false for one that is not. Call it on the frame's
// goroutine (in a system, or between frames).
func (p *Plugin) ShaderStatus(program string) (ShaderStatus, bool) {
	for _, e := range p.shaders {
		if e.program != program {
			continue
		}
		p.pollShader(e)
		st := ShaderStatus{Asset: e.guid, Revision: e.applied, Reloads: e.reloads, Pending: e.seq != 0, Err: e.err}
		if e.assetErr != nil {
			st.Err = fmt.Errorf("scenerender: shader %q: %w", program, e.assetErr)
		}
		return st, true
	}
	return ShaderStatus{}, false
}

// updateShaders sends each bound asset's new source to the renderer, and
// collects the results of background reloads. It allocates nothing while
// nothing changes.
func (p *Plugin) updateShaders() {
	for _, e := range p.shaders {
		st := p.reg.Status(e.h)
		switch st.State {
		case assets.StateReady:
			e.assetErr = st.Err // a failed re-bake keeps the last good contents
			if st.Err == nil {
				e.assetLogged = false
			} else if !e.assetLogged {
				e.assetLogged = true
				p.log.Error("scenerender: reloading shader; keeping the last good one", "shader", e.program, "err", st.Err)
			}
			if st.Revision != e.rev {
				if sh, ok := p.reg.Shader(e.h); ok {
					e.rev = st.Revision
					p.sendShader(e, sh)
				}
			}
		case assets.StateFailed:
			e.assetErr = st.Err
			if !e.assetLogged {
				e.assetLogged = true
				p.log.Error("scenerender: loading shader", "shader", e.program, "err", st.Err)
			}
		}
		p.pollShader(e)
	}
}

// pollShader collects the result of e's background reload, if it is done.
func (p *Plugin) pollShader(e *shaderEntry) {
	if e.seq == 0 {
		return
	}
	bg, ok := p.r.(gfx.BackgroundShaderReloader)
	if !ok {
		e.seq = 0
		return
	}
	if rs := bg.ShaderReload(e.program); rs.Done >= e.seq {
		e.seq = 0
		p.shaderDone(e, rs.Err)
	}
}

// sendShader replaces the program's source with the asset's: in the
// background where the renderer can, else at once.
func (p *Plugin) sendShader(e *shaderEntry, sh *assets.Shader) {
	e.src = sh
	if bg, ok := p.r.(gfx.BackgroundShaderReloader); ok {
		if err := bg.RequestShaderReload(e.program, sh.Source); err != nil {
			e.seq = 0
			p.shaderDone(e, err)
			return
		}
		e.seq = bg.ShaderReload(e.program).Requested
		return
	}
	p.shaderDone(e, p.r.ReloadShader(e.program, sh.Source))
}

// shaderDone records the result of sending revision e.rev.
func (p *Plugin) shaderDone(e *shaderEntry, err error) {
	if err == nil {
		e.err, e.applied = nil, e.rev
		e.reloads++
		p.log.Debug("scenerender: shader reloaded", "shader", e.program, "revision", e.rev)
		return
	}
	e.err = locateShaderError(e.program, e.src, err)
	p.log.Error("scenerender: shader reload failed; keeping the last good shader", "shader", e.program, "err", e.err)
}

// locateShaderError prefixes err with the asset file and line it names: a
// renderer error names a line of the source it was given, which is the
// asset's WGSL with its #includes expanded.
func locateShaderError(program string, src *assets.Shader, err error) error {
	var se *gfx.ShaderError
	if src != nil && errors.As(err, &se) && se.File == program {
		if file, line, ok := src.Origin(se.Line); ok {
			return fmt.Errorf("%s:%d: %w", file, line, err)
		}
	}
	return fmt.Errorf("scenerender: shader %q: %w", program, err)
}

// resetShaders makes every bound source be sent again, to a new renderer.
func (p *Plugin) resetShaders() {
	for _, e := range p.shaders {
		e.rev, e.seq, e.applied = 0, 0, 0
	}
}
