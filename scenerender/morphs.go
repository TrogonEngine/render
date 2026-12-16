package scenerender

import (
	"github.com/trogonengine/core"
	"github.com/trogonengine/core/contracts/assets"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/core/contracts/world"
)

// meshMorphs are the morph targets of an uploaded mesh, as a scene names
// them.
type meshMorphs struct {
	index    map[core.Value]int32 // by name
	defaults []float32            // by target
	// found caches where the targets of each list of names that a
	// gfx.morph_weights has used are; -1 is not in this mesh. Lists are
	// interned and few.
	found map[core.Array][]int32
}

// load takes the targets of m, which a hot reload may have changed.
func (s *meshMorphs) load(m *assets.Mesh) {
	*s = meshMorphs{}
	if len(m.Morphs) == 0 {
		return
	}
	s.index, s.found = make(map[core.Value]int32, len(m.Morphs)), map[core.Array][]int32{}
	for i := range m.Morphs {
		t := &m.Morphs[i]
		s.defaults = append(s.defaults, t.Weight)
		if name, err := core.NewText(t.Name); err == nil {
			s.index[core.TextValue(name)] = int32(i)
		}
	}
}

func (s *meshMorphs) targets(names core.Array, n int) []int32 {
	at, ok := s.found[names]
	if !ok {
		at = make([]int32, n)
		for i := range at {
			at[i] = -1
			if t, ok := s.index[names.At(i)]; ok {
				at[i] = t
			}
		}
		s.found[names] = at
	}
	return at
}

// weights adds an entity's morph weights to the packet: its
// gfx.morph_weights over the defaults of the mesh. The renderer checks their
// values.
func (p *Plugin) weights(e world.Entity, s *meshMorphs) gfx.MorphRange {
	if len(s.defaults) == 0 {
		return gfx.MorphRange{}
	}
	p.scratch = append(p.scratch[:0], s.defaults...)
	if w := p.morphs.Get(e); w != nil {
		for i, t := range s.targets(w.Targets, w.Len()) {
			if t >= 0 {
				p.scratch[t] = w.At(i)
			}
		}
	}
	return p.packet.AddMorphs(p.scratch)
}
