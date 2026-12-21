package render

import (
	"fmt"
	"math"
	"math/bits"
	"slices"
	"strings"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
)

// Morph targets (blend shapes). A mesh's deltas are in a buffer of its own,
// and the active weights of every instance share a buffer with range updates.
// Instances with an active weight draw in batches of their own with programs
// that morph each vertex (morph.wgsl); everything else draws as if there
// were no morph targets.

// morphs is the renderer's state for them.
type morphs struct {
	custom          map[string]uint32 // material name to SKINNED bit (next bit is MORPHED)
	valid, previous int               // bytes mirrored on the device, then available for comparison during packing
	uploads         instanceUploads
	registered      bool      // the programs are
	rigid, skinned  bool      // some mesh, without or with a skin, has targets
	states          []uint32  // what morphs each of the packet's instances (see morphed); empty if nothing does
	active          []morphed // one per packed weight set, shared across adjacent submeshes
	last            morphed   // the last instance's
	lastMesh        gfx.MeshID
	lastRange       gfx.MorphRange
	count           uint32 // weights in data
	data            []byte
	buf             gfx.BufferID
	capacity        uint32 // weights
	gen             uint32 // of buf and the joint buffer
}

// meshMorphs is what a mesh with targets has of its own.
type meshMorphs struct {
	targets []morphTarget
	deltas  gfx.BufferID
	group   gfx.BindGroupID
	gen     uint32 // the morphs.gen that group binds
}

type morphTarget struct {
	address, stride uint32
	scale           mgl32.Vec3 // of the position, normal and tangent deltas
	reach           float32    // the furthest a vertex moves
	spread          float32    // the furthest two vertices part
}

// morphed is how an instance is morphed: where its weights are, as the
// vertex shader takes it (0 if it is not), how far they move a vertex, and
// how much further from the full mesh they can carry a LOD.
type morphed struct {
	state        uint32
	grow, spread float32
	changed      bool // exact record comparison before merging upload spans
}

const morphCountBits = 5 // of a state; the rest is the first weight

// morphPrograms are the programs that can morph, with the number of features
// each has of its own.
func morphPrograms() [8]struct {
	name, morph, skinMorph string
	features               int
} {
	return [8]struct {
		name, morph, skinMorph string
		features               int
	}{
		{LitShader, LitShader + ".morph", LitShader + ".skin.morph", 3},
		{depthShader, depthShader + ".morph", depthShader + ".skin.morph", 0},
		{depthMaskShader, depthMaskShader + ".morph", depthMaskShader + ".skin.morph", 0},
		{shadowShader, shadowShader + ".morph", shadowShader + ".skin.morph", 0},
		{shadowMask, shadowMask + ".morph", shadowMask + ".skin.morph", 0},
		{pickShader, pickShader + ".morph", pickShader + ".skin.morph", 0},
		{pickMaskShader, pickMaskShader + ".morph", pickMaskShader + ".skin.morph", 0},
		{motionShader, motionShader + ".morph", motionShader + ".skin.morph", 0},
	}
}

// morphKey is the key that draws as k does, with the vertices morphed.
func morphKey(k gfx.PipelineKey, skinned bool) gfx.PipelineKey {
	for _, p := range morphPrograms() {
		if p.name != k.Shader {
			continue
		}
		k.Shader = p.morph
		k.Features |= 1 << p.features
		if skinned {
			k.Shader = p.skinMorph
			k.Features |= 1 << (p.features + 1)
		}
		return k
	}
	return k
}

// registerMorphs adds the programs, when the first mesh with targets comes.
func (r *Renderer) registerMorphs() error {
	if r.morphs.registered {
		return nil
	}
	rigid := layoutMorph()
	skinned := gfx.BindGroupLayoutDesc{Label: "skin.morph", Entries: append(layoutSkin().Entries, rigid.Entries...)}
	var err error
	if r.lay.morph == 0 {
		if r.lay.morph, err = r.dev.CreateBindGroupLayout(&rigid); err != nil {
			return err
		}
	}
	if r.lay.skinMorph == 0 {
		if r.lay.skinMorph, err = r.dev.CreateBindGroupLayout(&skinned); err != nil {
			return err
		}
	}
	for _, b := range builtinPrograms() {
		if !b.mesh || b.name == errorShader {
			continue
		}
		text, _ := builtinFile(b.file)
		p := gfx.ShaderProgram{Name: b.name, WGSL: text, Features: b.features, VertexEntry: b.vertex, FragmentEntry: b.fragment}
		for _, skin := range []bool{false, true} {
			v := p
			features, group := []string{"MORPHED"}, r.lay.morph
			if skin {
				features, group = []string{"SKINNED", "MORPHED"}, r.lay.skinMorph
				v.Name += ".skin"
			}
			v.Name += ".morph"
			v.VertexLayouts = [][]gfx.VertexBufferLayout{morphVertexLayout(b.name, skin)}
			v.Features = append(slices.Clone(b.features), features...)
			v.BindGroupLayouts = append(b.groups(&r.lay), group)
			if err := r.cache.registerBuiltin(&v); err != nil {
				return err
			}
		}
	}
	r.morphs.registered = true
	return nil
}

// morphKeys are the variants of keys that the uploaded meshes need.
func (r *Renderer) morphKeys(keys ...gfx.PipelineKey) []gfx.PipelineKey {
	var out []gfx.PipelineKey
	for _, k := range keys {
		if bit := r.morphs.custom[k.Shader]; bit != 0 {
			k.Features |= bit << 1
			if r.morphs.rigid {
				out = append(out, k)
			}
			if r.morphs.skinned {
				k.Features |= bit
				out = append(out, k)
			}
			continue
		}
		if r.morphs.rigid {
			if m := morphKey(k, false); m != k {
				out = append(out, m)
			}
		}
		if r.morphs.skinned {
			if m := morphKey(k, true); m != k {
				out = append(out, m)
			}
		}
	}
	return out
}

// morphSceneKeys are the keys that draw morphed meshes in any material.
func (r *Renderer) morphSceneKeys() []gfx.PipelineKey {
	keys := []gfx.PipelineKey{depthKey(false), depthKey(true), shadowKey(false), shadowKey(true), r.defMat.lit, r.defMat.capture}
	if r.temporal() {
		keys = append(keys, motionKey())
	}
	if r.msaa() || r.anyMSAA() {
		keys = append(keys, multisampled(r.defMat.lit, true))
	}
	return r.morphKeys(keys...)
}

// requestMorphs queues the pipelines that the first mesh with targets, or the
// first with a skin too, needs: the built-in ones and the materials'.
func (r *Renderer) requestMorphs(skinned bool) {
	used := &r.morphs.rigid
	if skinned {
		used = &r.morphs.skinned
	}
	if *used {
		return
	}
	*used = true
	if !r.builtins {
		return
	}
	if !r.cfg.NoBackgroundPrewarm {
		r.cache.Request(r.morphSceneKeys()...)
	}
	for _, m := range r.materials.All() {
		r.cache.Request(r.morphKeys(m.keys()...)...)
		if r.msaa() || r.anyMSAA() {
			r.cache.Request(r.morphKeys(multisampled(m.lit, true))...)
		}
	}
}

// packMorphs lays a mesh's deltas out as morph.wgsl reads them. It returns
// nil for a mesh without targets.
func packMorphs(m *gfx.MeshData, verts uint32) ([]morphTarget, []uint32, error) {
	if len(m.Morphs) == 0 {
		return nil, nil, nil
	}
	targets := make([]morphTarget, len(m.Morphs))
	var words []uint32
	for k := range m.Morphs {
		src, t := &m.Morphs[k], &targets[k]
		n := len(src.Vertices)
		for i, v := range src.Vertices {
			if v >= verts || i > 0 && v <= src.Vertices[i-1] {
				return nil, nil, fmt.Errorf("render: mesh %q morph target %d: delta %d is for vertex %d of %d, out of range or order", m.Label, k, i, v, verts)
			}
		}
		attrs := [3][][3]float32{src.Position, src.Normal, src.Tangent}
		for a, d := range attrs {
			if len(d) != 0 && len(d) != n {
				return nil, nil, fmt.Errorf("render: mesh %q morph target %d: %d %s deltas for %d vertices", m.Label, k, len(d), [3]string{"position", "normal", "tangent"}[a], n)
			}
			for i, v := range d {
				for _, x := range v {
					if !finite(x) {
						return nil, nil, fmt.Errorf("render: mesh %q morph target %d: vertex %d changes by %v", m.Label, k, src.Vertices[i], v)
					}
					t.scale[a] = max(t.scale[a], x, -x)
				}
			}
		}
		if t.scale == (mgl32.Vec3{}) {
			continue // nothing moves
		}
		var lo, hi mgl32.Vec3
		for _, d := range src.Position {
			v := mgl32.Vec3(d)
			t.reach = max(t.reach, v.Len())
			for a := range 3 {
				lo[a], hi[a] = min(lo[a], v[a]), max(hi[a], v[a])
			}
		}
		// Room for the rounding to 16 bits, which is below 3e-5.
		t.reach *= 1.0001
		t.spread = hi.Sub(lo).Len() * 1.0001

		// Four-word alignment leaves two bits in the word address for
		// the format. See morph.wgsl. Only position-only targets can
		// bypass the masks entirely when every vertex moves.
		for len(words)%4 != 0 {
			words = append(words, 0)
		}
		var format uint32
		switch {
		case t.scale[2] > 0:
			format, t.stride = 3, 5
		case t.scale[1] > 0:
			format, t.stride = 2, 3
		case uint32(n) != verts:
			format, t.stride = 1, 2
		default:
			format, t.stride = 0, 2
		}
		blocks := uint32(len(words))
		t.address = blocks | format
		if format != 0 {
			words = append(words, make([]uint32, (verts+31)/32*2)...)
			for _, v := range src.Vertices {
				words[blocks+v/32*2] |= 1 << (v % 32)
			}
			// Store the absolute offset of each block's first delta.
			// The per-frame record needs only the tagged block address.
			first := uint32(len(words))
			for b := blocks; b < uint32(len(words)); b += 2 {
				words[b+1] = first
				first += uint32(bits.OnesCount32(words[b])) * t.stride
			}
		}
		for i := range n {
			var q [10]uint32
			for a, d := range attrs {
				if t.scale[a] > 0 {
					for j, x := range d[i] {
						q[3*a+j] = snorm16(x, t.scale[a])
					}
				}
			}
			for w := range t.stride {
				words = append(words, q[2*w]|q[2*w+1]<<16)
			}
		}
	}
	if len(words) == 0 {
		words = make([]uint32, 1) // no buffer is empty
	}
	return targets, words, nil
}

func snorm16(x, scale float32) uint32 {
	return uint32(uint16(int16(math.Round(float64(x) / float64(scale) * 32767))))
}

// createMorphs uploads a mesh's targets.
func (r *Renderer) createMorphs(label string, targets []morphTarget, words []uint32, skinned bool) (*meshMorphs, error) {
	size := uint64(len(words)) * 4
	if limit := r.cullLimit(); size > limit {
		return nil, fmt.Errorf("render: mesh %q: its morph targets take %d bytes (limit %d)", label, size, limit)
	}
	if err := r.registerMorphs(); err != nil {
		return nil, fmt.Errorf("render: morph targets: %w", err)
	}
	buf, err := r.dev.CreateBuffer(&gfx.BufferDesc{Label: label + ".morphs", Size: size, Usage: gfx.BufferStorage | gfx.BufferCopyDst, Tag: gfx.MemMesh})
	if err != nil {
		return nil, err
	}
	if err := r.dev.WriteBuffer(buf, 0, uint32Bytes(words)); err != nil {
		_ = r.dev.Release(buf.Resource())
		return nil, err
	}
	r.requestMorphs(skinned)
	return &meshMorphs{targets: targets, deltas: buf}, nil
}

func (m *meshMorphs) free(r *Renderer) {
	if m == nil {
		return
	}
	r.Defer(m.group.Resource())
	r.Defer(m.deltas.Resource())
}

func (s *morphs) reset() {
	// A failed packet can stop midway through packing. Trust the staging
	// bytes again only after a successful upload.
	s.previous, s.valid = s.valid, 0
	s.uploads.count = 0
	s.active = s.active[:0]
	s.states, s.data, s.count = s.states[:0], s.data[:0], 0
	s.last, s.lastMesh, s.lastRange = morphed{}, 0, gfx.MorphRange{}
}

// state is what morphs the packet's instance i, or 0.
func (s *morphs) state(i int32) uint32 {
	return s.shape(i).state
}

func (s *morphs) shape(i int32) morphed {
	if len(s.states) == 0 || s.states[i] == 0 {
		return morphed{}
	}
	return s.active[s.states[i]-1]
}

// morphInstance picks the weights of the packet's instance i, of mesh m, and
// adds them to the frame's. Instances in a row that share a mesh and weights,
// such as the submeshes of one entity, share them here too.
func (r *Renderer) morphInstance(p *gfx.FramePacket, i int, m *mesh) (morphed, error) {
	in, s := &p.Instances[i], &r.morphs
	if uint64(in.Morphs.First)+uint64(in.Morphs.Count) > uint64(len(p.Morphs)) {
		return morphed{}, fmt.Errorf("render: instance %d has morph weights %d+%d of %d", i, in.Morphs.First, in.Morphs.Count, len(p.Morphs))
	}
	// Ordinary custom vertex programs have no morph input.
	if mat, ok := r.material(in.Material); ok && mat.lit.Shader != LitShader && r.morphs.custom[mat.lit.Shader] == 0 {
		return morphed{}, nil
	}
	if s.lastMesh != in.Mesh || s.lastRange != in.Morphs {
		s.last, s.lastMesh, s.lastRange = r.packWeights(p.Morphs[in.Morphs.First:][:in.Morphs.Count], m.morphs.targets), in.Mesh, in.Morphs
		if s.last.state != 0 {
			s.active = append(s.active, s.last)
		}
	}
	if s.last.state == 0 {
		return s.last, nil
	}
	if len(s.states) == 0 {
		s.states = slices.Grow(s.states, len(p.Instances))[:len(p.Instances)]
		clear(s.states)
	}
	s.states[i] = uint32(len(s.active))
	r.stats.Morphs.Instances++
	return s.last, nil
}

// packWeights appends the strongest weights, strongest first.
func (r *Renderer) packWeights(weights []gfx.MorphWeight, targets []morphTarget) (out morphed) {
	return r.packWeightSet(&r.morphs, weights, targets)
}
func (r *Renderer) packWeightSet(s *morphs, weights []gfx.MorphWeight, targets []morphTarget) (out morphed) {
	stronger := func(a, b gfx.MorphWeight) bool {
		x, y := max(a.Weight, -a.Weight), max(b.Weight, -b.Weight)
		return x > y || x == y && a.Target < b.Target
	}
	var best [gfx.MaxActiveMorphs + 1]gfx.MorphWeight
	n := 0
	for _, w := range weights {
		if int64(w.Target) >= int64(len(targets)) || w.Weight == 0 || targets[w.Target].stride == 0 {
			continue
		}
		if t := &targets[w.Target]; !finite(w.Weight * max(t.scale[1], t.scale[2], t.reach, t.spread)) {
			continue
		}
		at := n
		for at > 0 && stronger(w, best[at-1]) {
			best[at] = best[at-1]
			at--
		}
		best[at] = w
		if n++; n > gfx.MaxActiveMorphs {
			n--
			r.stats.Morphs.Overflow++
		}
	}
	if n == 0 {
		return out
	}
	if limit := min(r.cullLimit()/gpuMorphActiveSize, 1<<(32-morphCountBits)); uint64(s.count)+uint64(n) > limit {
		r.stats.Morphs.Overflow += n
		return out
	}
	out.state = s.count<<morphCountBits | uint32(n)
	at := len(s.data)
	end := at + n*gpuMorphActiveSize
	s.data = slices.Grow(s.data, n*gpuMorphActiveSize)[:end]
	for _, w := range best[:n] {
		t := &targets[w.Target]
		if updateRecord16(s.data[at:], t.scale[0]*w.Weight, t.scale[1]*w.Weight, t.scale[2]*w.Weight, t.address) || at >= s.previous {
			s.uploads.add(at, at+gpuMorphActiveSize)
			out.changed = true
		}
		at += gpuMorphActiveSize
		size := max(w.Weight, -w.Weight)
		out.grow += size * t.reach
		out.spread += size * t.spread
	}
	s.count += uint32(n)
	r.stats.Morphs.Weights += n
	return out
}

// uploadMorphs writes the frame's weights, and binds them to the meshes that
// the batches draw with them.
func (r *Renderer) uploadMorphs() error {
	s := &r.morphs
	if s.count == 0 {
		return nil
	}
	if s.count > s.capacity {
		capacity := max(s.capacity, 64)
		for capacity < s.count {
			capacity *= 2
		}
		// Growth may round a valid request past a non-power-of-two device limit.
		capacity = uint32(min(uint64(capacity), r.cullLimit()/gpuMorphActiveSize))
		buf, err := r.dev.CreateBuffer(&gfx.BufferDesc{Label: "morph.weights", Size: uint64(capacity) * gpuMorphActiveSize, Usage: gfx.BufferStorage | gfx.BufferCopyDst, Tag: gfx.MemInstance})
		if err != nil {
			return fmt.Errorf("render: morph weights: %w", err)
		}
		r.Defer(s.buf.Resource())
		s.buf, s.capacity = buf, capacity
		s.uploads.count = 0
		s.uploads.add(0, len(s.data))
		s.gen++
	}
	if err := s.uploads.write(r.dev, s.buf, s.data); err != nil {
		return err
	}
	s.valid = len(s.data)
	for _, b := range r.batches {
		if !b.morphed {
			continue
		}
		m, ok := r.meshes.Get(meshHandle(b.mesh))
		if !ok || m.morphs.group != 0 && m.morphs.gen == s.gen {
			continue
		}
		bindings := morphBindings{MorphDeltas: m.morphs.deltas, MorphActive: s.buf}
		desc := gfx.BindGroupDesc{Label: "morph", Layout: r.lay.morph, Entries: bindings.entries()}
		if m.joints != 0 {
			skin := skinBindings{Joints: r.shared.joints}
			desc.Layout, desc.Entries = r.lay.skinMorph, append(skin.entries(), desc.Entries...)
		}
		g, err := r.dev.CreateBindGroup(&desc)
		if err != nil {
			return fmt.Errorf("render: morph weights: %w", err)
		}
		r.Defer(m.morphs.group.Resource())
		m.morphs.group, m.morphs.gen = g, s.gen
	}
	return nil
}

func (s *morphs) free(r *Renderer) {
	r.Defer(s.buf.Resource())
	s.buf, s.capacity = 0, 0
}

// bindShape binds what a batch's vertices are skinned and morphed with.
func (r *Renderer) bindShape(b batch, m *mesh) {
	switch {
	case b.morphed:
		r.cmds.SetBindGroup(groupMorph, m.morphs.group)
	case m.joints != 0:
		r.cmds.SetBindGroup(groupSkin, r.shared.skinGroup)
	}
}

// waitsForMorph reports whether a pipeline that is not there yet morphs. Such
// ones are built in the background: a face that starts to move must not
// stall the frame.
func waitsForMorph(k gfx.PipelineKey) bool { return strings.HasSuffix(k.Shader, ".morph") }
