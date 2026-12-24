package render

import (
	"fmt"

	"github.com/trogonengine/core/contracts/gfx"
)

// The ray programs meet every light at every hit, so their code for light
// channels, tubes and the second directional light is in a variant too
// (light_extras.go). Its compute pipelines build in the background; until
// one is ready the ordinary program traces, which takes a tube for a
// two-sided rectangle and does not know the rest.
type rayLightExtras [4]rayLightBuild

type rayLightBuild struct {
	done chan struct{} // closed when the build ended; nil before the first use
	id   gfx.PipelineID
	sh   gfx.ShaderID // to free once built
	err  error
	said bool
}

// rayPipeline picks the program that traces this frame: base, or its
// variant when the lights need it. file and entry name the program.
func (r *Renderer) rayPipeline(base gfx.PipelineID, file, entry string, native bool) gfx.PipelineID {
	if !r.lightExtras.on {
		return base
	}
	i := 0
	if file != "rt.wgsl" {
		i = 2
	}
	groups := []gfx.BindGroupLayoutID{r.lay.frame, r.lay.rtCompute}
	if native {
		i++
		groups = append(groups, r.rt.native.layout)
	}
	b := &r.rayLights[i]
	if b.done == nil {
		b.done = make(chan struct{})
		go func() {
			defer close(b.done)
			if b.sh, b.err = r.rayProgram(file, native, true); b.err == nil {
				b.id, b.err = r.dev.CreateComputePipeline(&gfx.ComputePipelineDesc{Label: file + ".lights", Shader: b.sh, Entry: entry, BindGroupLayouts: groups})
			}
		}()
	}
	select {
	case <-b.done:
	default:
		r.incomplete = true
		return base
	}
	r.Defer(b.sh.Resource())
	b.sh = 0
	if b.err != nil {
		if !b.said {
			b.said = true
			r.log.Error("render: rays miss light channels, tubes and the moon", "err", fmt.Errorf("%s: %w", file, b.err))
		}
		return base
	}
	return b.id
}

func (x *rayLightExtras) free(r *Renderer) {
	for i := range x {
		if x[i].done != nil {
			<-x[i].done
			r.Defer(x[i].id.Resource())
			r.Defer(x[i].sh.Resource())
		}
	}
	*x = rayLightExtras{}
}
