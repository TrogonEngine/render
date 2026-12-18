package render

import (
	"sync"

	"github.com/trogonengine/core/contracts/gfx"
)

// A shader module includes all entry points. Different programs can use
// it with independent pipeline descriptors. Count every acquisition,
// including callers waiting for a concurrent build of the same source.
type builtinModule struct {
	load func() (gfx.ShaderID, error)
	refs int
}

// compileBuiltin keys by the complete WGSL after include and feature
// expansion. Neither the application nor a hot reload can join this pool.
func (c *pipelineCache) compileBuiltin(desc *gfx.ShaderDesc) (gfx.ShaderID, error) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return 0, gfx.ErrClosed
	}
	m := c.modules[desc.WGSL]
	if m == nil {
		m = &builtinModule{load: sync.OnceValues(func() (gfx.ShaderID, error) {
			id, err := createBuiltinShader(c.dev, desc)
			c.mu.Lock()
			if err == nil {
				c.moduleSources[id] = desc.WGSL
			} else {
				delete(c.modules, desc.WGSL) // allow another request to retry
			}
			c.mu.Unlock()
			return id, err
		})}
		c.modules[desc.WGSL] = m
	}
	m.refs++
	c.mu.Unlock()

	// The driver can block. Keep lookups and unrelated compiles independent.
	return m.load()
}

// dropModuleLocked returns true when the caller owns the last reference
// and should release or retire the handle. Project modules are private.
func (c *pipelineCache) dropModuleLocked(id gfx.ShaderID) bool {
	src, shared := c.moduleSources[id]
	if !shared {
		return true
	}
	m := c.modules[src]
	m.refs--
	if m.refs != 0 {
		return false
	}
	delete(c.modules, src)
	delete(c.moduleSources, id)
	return true
}
