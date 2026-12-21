package dynamicgi

import (
	"cmp"
	"fmt"
	"math"
	"slices"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// Sources retains the same immutable CPU assets passed to CreateMesh and
// CreateMaterial. An instance with material zero uses the white default.
// Supply all visible handles, including off-camera shadow casters.
type Sources struct {
	// Skin supplies GPU palettes when using the GPU tree builder.
	Skin *Skinning
	// SkipStale discards instances whose mesh or material has already
	// been destroyed after packet extraction, matching raster submission.
	SkipStale bool
	// Specular includes reflected and refracted secondary light from
	// explicit materials. The output remains diffuse irradiance.
	Specular  bool
	Meshes    map[gfx.MeshID]*gfx.MeshData
	Materials map[gfx.MaterialID]*gfx.MaterialDesc
	// Textures supplies mip zero of the base color, emission and metallic maps.
	// Use RGBA8 or BGRA8 (linear or sRGB). Replace the pointer on reload.
	Textures map[gfx.TextureID]*gfx.TextureData
	// Absorption is the RGB extinction coefficient per world unit inside
	// each closed glass volume. Missing entries transmit without absorption.
	// It applies only when Specular is enabled.
	Absorption map[gfx.MaterialID]mgl32.Vec3
}

type triangle struct {
	a, e1, e2, albedo, emission mgl32.Vec3
	source                      int
	material, uv                uint32
	opacity, cutoff             float32
}
type node struct {
	lo, hi                       mgl32.Vec3
	escape, first, count, parent int
	marked                       bool
}
type world struct {
	tris                      []triangle
	nodes                     []node
	slots                     []slot
	changedNodes, changedTris []int
	area, buildArea           float64
	sun                       gfx.DirectionalLight
	lamps                     []emitter
	textures                  textureTable
}

// A changed light only needs a new settings buffer. Compare mesh identities,
// instance parameters and animation data before touching vertex buffers.
type part struct {
	gfx.Instance
	mesh         *gfx.MeshData
	alpha        gfx.AlphaMode
	params       gfx.MaterialParams
	maps         textureSet
	material, uv uint32
	noShadow     bool
}

// Scene owns a mesh-based probe grid. Use it on the render thread and
// Close it before releasing its device.
type Scene struct {
	grid           *Grid
	bounces        int
	world          world
	parts, staging []part
	morphs         []gfx.MorphWeight
	palettes       []gfx.Palette
	joints         []mgl32.Mat4
	scratch        []triangle
	offsets        []int
	positions      []mgl32.Vec3
	gpu            *compute
	skinGeometry
}

// NewScene sets the diffuse path length in surface hits, including the
// first visible bounce. The optional baseline is added after projection.
func NewScene(volume gfx.IrradianceVolume, rays, bounces int) (*Scene, error) {
	if bounces < 1 || bounces > 8 {
		return nil, fmt.Errorf("dynamicgi: expected 1 to 8 bounces")
	}
	g, err := New(volume, rays)
	if err != nil {
		return nil, err
	}
	return &Scene{grid: g, bounces: bounces}, nil
}

// Volume is the last CPU snapshot. When Compute is used, it describes the
// resident grid and its initial coefficients. Updated SH stays on the GPU.
func (s *Scene) Volume() *gfx.IrradianceVolume { return s.grid.Volume() }

// CPU trees permute triangles into traversal order. GPU trees retain packet
// order. Never reuse one representation when switching between backends.
func (s *Scene) discardGeometry() {
	s.parts, s.staging, s.offsets = nil, nil, nil
	s.world = world{}
	s.skinGeometry = skinGeometry{}
	s.grid.pending = len(s.grid.base)
}

// Close waits only for the last compute dispatch that reads the scene.
func (s *Scene) Close() error {
	if s.gpu == nil {
		return nil
	}
	err := s.gpu.close()
	if err != nil && s.gpu.submitted != 0 {
		// Waiting failed before any resources were released. Keep them
		// attached so the caller can retry shutdown.
		return err
	}
	if s.gpu.builder != nil {
		s.discardGeometry()
	}
	s.gpu = nil
	s.grid.pending = len(s.grid.base)
	return err
}

// Update projects the current packet into immutable CPU snapshots. It
// returns the remaining probe count for an unchanged scene.
func (s *Scene) Update(p *gfx.FramePacket, src Sources, budget int) (int, error) {
	g := s.grid
	if s.gpu != nil {
		return g.pending, fmt.Errorf("dynamicgi: close GPU scene before switching to CPU")
	}
	if err := s.prepare(p, src, budget); err != nil {
		return g.pending, err
	}
	if g.pending == 0 {
		return 0, nil
	}
	v := *g.current
	v.SH = slices.Clone(v.SH)
	n := min(g.pending, budget)
	for i := range n {
		idx := (i + g.next) % len(g.base)
		at := probe(&v, idx)
		c := projectRays(g.base[idx], g.dirs, func(i int, d mgl32.Vec3) mgl32.Vec3 {
			return s.trace(at, d, uint32(i))
		})
		if !validCoefficients(c) {
			return g.pending, fmt.Errorf("dynamicgi: non-finite lighting at probe %d", idx)
		}
		v.SH[idx] = c
	}
	v.Version++
	g.current = &v
	g.next = (g.next + n) % len(g.base)
	g.pending -= n
	return g.pending, nil
}

func probe(v *gfx.IrradianceVolume, index int) (at mgl32.Vec3) {
	for axis, count := range v.Res {
		t := float32(.5)
		if count > 1 {
			t = float32(index%count) / float32(count-1)
		}
		at[axis] = v.Min[axis] + (v.Max[axis]-v.Min[axis])*t
		index /= count
	}
	return at
}

func (s *Scene) prepare(p *gfx.FramePacket, src Sources, budget int) error {
	if budget < 1 || p == nil {
		return fmt.Errorf("dynamicgi: expected a packet and a positive probe budget")
	}
	skin := src.Skin != nil
	if skin && (s.gpu == nil || s.gpu.builder == nil || src.Skin.Joints == 0) {
		return fmt.Errorf("%w: dynamicgi GPU skinning requires GPU tree construction and a palette", gfx.ErrUnsupported)
	}
	sun := p.Sun
	if !nonnegative(sun.Color) || !finite(sun.Direction.Len()) {
		return fmt.Errorf("dynamicgi: invalid sun")
	}
	if sun.Direction.Len() > 0 {
		sun.Direction = sun.Direction.Normalize()
	} else {
		sun.Color = mgl32.Vec3{}
	}
	s.staging = s.staging[:0]
	repack := false
	for i, in := range p.Instances {
		m := src.Meshes[in.Mesh]
		if m == nil {
			if src.SkipStale {
				continue
			}
			return fmt.Errorf("dynamicgi: instance %d: missing mesh %d", i, in.Mesh)
		}
		item := part{Instance: in, mesh: m, params: gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, 1}}}
		if in.Material != 0 {
			d := src.Materials[in.Material]
			if d == nil {
				if src.SkipStale {
					continue
				}
				return fmt.Errorf("dynamicgi: instance %d: missing material %d", i, in.Material)
			}
			item.alpha, item.params, item.noShadow = d.Alpha, d.Params, d.NoCastShadows
			var err error
			item.maps, err = resolveTextures(src, in.Material, d)
			if err != nil {
				return fmt.Errorf("dynamicgi: instance %d: %w", i, err)
			}
		}
		if slot := len(s.staging); slot < len(s.parts) {
			prev := &s.parts[slot]
			if item.maps != prev.maps || item.maps != (textureSet{}) && (item.mesh != prev.mesh || item.Submesh != prev.Submesh) {
				repack = true
			} else {
				item.material, item.uv = prev.material, prev.uv
			}
		} else if item.maps != (textureSet{}) {
			repack = true
		}
		s.staging = append(s.staging, item)
	}
	w := &s.world
	if len(s.parts) != len(s.staging) && len(w.textures) > 0 {
		repack = true
	}
	geometryChanged := !slices.Equal(s.parts, s.staging) || !slices.Equal(s.morphs, p.Morphs) || !slices.Equal(s.palettes, p.Palettes) || skin != s.skinned || !skin && !slices.Equal(s.joints, p.Joints)
	lightsChanged := sun != w.sun || len(p.Lights) != len(w.lamps)
	if !lightsChanged {
		for j, l := range p.Lights {
			if l != w.lamps[j].Light {
				lightsChanged = true
				break
			}
		}
	}
	if !geometryChanged && !lightsChanged {
		return nil
	}
	var lamps []emitter
	if lightsChanged {
		var err error
		_, lamps, err = prepare(nil, p.Lights)
		if err != nil {
			return err
		}
	}
	if geometryChanged {
		var table textureTable
		if repack {
			var err error
			table, err = packTextures(s.staging)
			if err != nil {
				return fmt.Errorf("dynamicgi: %w", err)
			}
		}
		changed, err := s.updateGeometry(p, skin)
		if err != nil {
			return err
		}
		if repack {
			w.textures = table
			if s.gpu != nil {
				s.gpu.texturesDirty = true
			}
			changed = true
		}
		s.parts, s.staging = s.staging, s.parts
		clear(s.staging)
		s.morphs = append(s.morphs[:0], p.Morphs...)
		s.palettes = append(s.palettes[:0], p.Palettes...)
		if skin {
			s.joints = s.joints[:0]
		} else {
			s.joints = append(s.joints[:0], p.Joints...)
		}
		if !changed && !lightsChanged {
			return nil
		}
	}
	if lightsChanged {
		w.sun, w.lamps = sun, lamps
	}
	s.restartProbes()
	return nil
}

func (s *Scene) restartProbes() {
	s.grid.pending = len(s.grid.base)
	if s.gpu != nil && s.gpu.filtered {
		s.grid.pending *= 4
	}
}

func (s *Scene) appendMesh(p *gfx.FramePacket, item *part, model int) error {
	m, params, in := item.mesh, item.params, &item.Instance
	opacity, threshold := float32(1), float32(0)
	if item.alpha == gfx.AlphaBlend || item.alpha == gfx.AlphaMask {
		opacity = params.BaseColor[3] * in.Color[3]
		if !finite(opacity) || !finite(params.AlphaCutoff) {
			return fmt.Errorf("invalid opacity or cutoff")
		}
		if item.alpha == gfx.AlphaBlend {
			threshold = -1
		} else {
			threshold = cutoff(params.AlphaCutoff)
		}
		if opacity <= 0 || opacity < threshold {
			return nil
		}
	}
	material := item.material
	if item.noShadow {
		material |= noShadow
	}
	metallic := params.Metallic
	if item.maps.metal != nil || item.maps.specular {
		metallic = 0
	}
	var albedo mgl32.Vec3
	for c := range albedo {
		albedo[c] = min(float32(1), in.Color[c]*params.BaseColor[c]*(1-metallic))
	}
	if !nonnegative(albedo) || !nonnegative(params.Emissive) {
		return fmt.Errorf("invalid reflectance or emission")
	}
	indices, err := meshIndices(m, in.Submesh)
	if err != nil {
		return err
	}
	stride := m.Format.Floats()
	n := len(m.Vertices) / stride
	if (m.Format != gfx.MeshPosNormal && m.Format != gfx.MeshPosNormalUVTangent) || len(m.Vertices)%stride != 0 || len(indices)%3 != 0 {
		return fmt.Errorf("invalid triangle data")
	}
	var joints []mgl32.Mat4
	if len(m.Skin) != 0 {
		if len(m.Skin) != n || in.Palette == 0 || uint64(in.Palette) > uint64(len(p.Palettes)) {
			return fmt.Errorf("invalid skin")
		}
		pal := p.Palettes[in.Palette-1]
		end := uint64(pal.First) + uint64(pal.Count)
		if pal.Count == 0 || pal.Count > gfx.MaxPaletteJoints || end > uint64(len(p.Joints)) {
			return fmt.Errorf("invalid palette")
		}
		if end > gfx.MaxFrameJoints {
			return nil // The raster and ray passes omit the entire instance.
		}
		joints = p.Joints[pal.First:end]
	}
	pos := slices.Grow(s.positions[:0], n)[:n]
	s.positions = pos
	for j := range n {
		pos[j] = mgl32.Vec3(m.Vertices[j*stride:][:3])
	}
	skin := model >= 0
	if skin {
		count := uint64(len(s.skinScratch)/skinStride) + uint64(len(indices)/3)
		if err := checkSkinSize(s.gpu.dev.Caps().Limits, count, uint64(model)+1); err != nil {
			return err
		}
	}
	if err := deform(p, in, m, pos, joints, skin); err != nil {
		return err
	}
	for j, v := range pos {
		world := in.Transform.Mul4x1(v.Vec4(1)).Vec3()
		if !skin {
			pos[j] = world
		}
		if !valid(world) {
			return fmt.Errorf("invalid world vertex")
		}
	}
	for j := 0; j < len(indices); j += 3 {
		i0, i1, i2 := indices[j], indices[j+1], indices[j+2]
		if uint64(max(i0, i1, i2)) >= uint64(n) {
			return fmt.Errorf("invalid index")
		}
		a := pos[i0]
		e1, e2 := pos[i1].Sub(a), pos[i2].Sub(a)
		area := e1.Cross(e2).LenSqr()
		if !finite(area) {
			return fmt.Errorf("invalid face")
		}
		if skin {
			// A degenerate bind triangle can unfold under animation.
			s.appendSkin(item, p.Palettes[in.Palette-1].First, uint32(model), pos, indices[j:j+3])
		} else if area == 0 {
			continue
		}
		uv := item.uv
		if uv != 0 {
			uv += uint32(j) * 2
		}
		s.scratch = append(s.scratch, triangle{a: a, e1: e1, e2: e2, albedo: albedo, emission: params.Emissive,
			material: material, uv: uv, opacity: opacity, cutoff: threshold})
	}
	return nil
}

func meshIndices(m *gfx.MeshData, submesh uint32) ([]uint32, error) {
	indices := m.Indices
	if len(m.Submeshes) > 0 {
		if uint64(submesh) >= uint64(len(m.Submeshes)) {
			return nil, fmt.Errorf("invalid submesh")
		}
		r := m.Submeshes[submesh]
		if uint64(r.First)+uint64(r.Count) > uint64(len(indices)) {
			return nil, fmt.Errorf("invalid index range")
		}
		indices = indices[r.First:][:r.Count]
	} else if submesh != 0 {
		return nil, fmt.Errorf("invalid submesh")
	}
	return indices, nil
}

func cutoff(x float32) float32 {
	if x == 0 {
		return .5
	}
	return x
}

// Match the renderer's active-target budget. Normal-only and tangent-only
// targets use slots too, while targets with all-zero deltas are discarded.
func hasDeltas(target *gfx.MorphTarget) bool {
	for _, deltas := range [...][][3]float32{target.Position, target.Normal, target.Tangent} {
		for _, d := range deltas {
			if d != ([3]float32{}) {
				return true
			}
		}
	}
	return false
}

func deform(p *gfx.FramePacket, in *gfx.Instance, m *gfx.MeshData, pos []mgl32.Vec3, joints []mgl32.Mat4, gpu bool) error {
	if r := in.Morphs; r.Count > 0 {
		if uint64(r.First)+uint64(r.Count) > uint64(len(p.Morphs)) {
			return fmt.Errorf("invalid morph weights")
		}
		var active []gfx.MorphWeight
		for _, w := range p.Morphs[r.First:][:r.Count] {
			if w.Weight != 0 && finite(w.Weight) && uint64(w.Target) < uint64(len(m.Morphs)) && hasDeltas(&m.Morphs[w.Target]) {
				active = append(active, w)
			}
		}
		slices.SortFunc(active, func(a, b gfx.MorphWeight) int {
			if k := cmp.Compare(math.Abs(float64(b.Weight)), math.Abs(float64(a.Weight))); k != 0 {
				return k
			}
			return cmp.Compare(a.Target, b.Target)
		})
		for _, w := range active[:min(len(active), gfx.MaxActiveMorphs)] {
			target := m.Morphs[w.Target]
			if len(target.Position) == 0 {
				continue
			}
			if len(target.Position) != len(target.Vertices) {
				return fmt.Errorf("invalid morph deltas")
			}
			for i, j := range target.Vertices {
				if uint64(j) >= uint64(len(pos)) {
					return fmt.Errorf("invalid morph vertex")
				}
				pos[j] = pos[j].Add(mgl32.Vec3(target.Position[i]).Mul(w.Weight))
			}
		}
	}
	for i, inf := range m.Skin {
		var total float32
		var v mgl32.Vec3
		for k, w := range inf.Weights {
			if w == 0 {
				continue
			}
			if w < 0 || !finite(w) || int(inf.Joints[k]) >= len(joints) {
				return fmt.Errorf("invalid influence")
			}
			if !gpu {
				v = v.Add(joints[inf.Joints[k]].Mul4x1(pos[i].Vec4(1)).Vec3().Mul(w))
			}
			total += w
		}
		if total == 0 || !finite(total) {
			return fmt.Errorf("empty influence")
		}
		if !gpu {
			pos[i] = v.Mul(1 / total)
		}
	}
	return nil
}
