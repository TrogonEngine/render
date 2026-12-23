package geometrypages

import (
	"cmp"
	"errors"
	"fmt"
	"math"
	"slices"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// Hierarchy owns compact, immutable meshes in CPU memory. Pages and meshes
// share the same indices. Roots is the minimum number of slots for display.
type Hierarchy struct {
	Pages            []Page
	Roots, PageBytes int
	meshes           []*gfx.MeshData
}

// Load returns a page for rendering or offline storage. Do not mutate it.
func (h *Hierarchy) Load(index int) (*gfx.MeshData, error) {
	if index < 0 || index >= len(h.meshes) {
		return nil, fmt.Errorf("geometrypages: no page %d", index)
	}
	return h.meshes[index], nil
}

// Config binds this hierarchy to the stream's in-memory loader.
func (h *Hierarchy) Config(slots int, pixelError float32) Config {
	return Config{Pages: h.Pages, Load: h.Load, PageBytes: h.PageBytes, Slots: slots, PixelError: pixelError}
}

// Partition builds a forest of mesh patches in object coordinates. Supply one
// material per submesh (one for an unsplit mesh), or nil for default shading.
// Existing meshlets and LODs are discarded. Each leaf contains original
// triangles and each parent conservatively simplifies a pair of children.
// Patches that cannot be merged within pageBytes remain separate roots.
func Partition(src *gfx.MeshData, pageBytes int, materials []gfx.MaterialID) (*Hierarchy, error) {
	if src == nil || src.Format > gfx.MeshPosNormalUVTangentUV1Color {
		return nil, errors.New("geometrypages: expected a supported mesh")
	}
	stride := src.Format.Floats()
	nv := len(src.Vertices) / stride
	if nv == 0 || len(src.Vertices)%stride != 0 || len(src.Indices) == 0 || len(src.Indices)%3 != 0 || uint64(len(src.Indices)) > math.MaxUint32 || uint64(nv) > math.MaxUint32 {
		return nil, errors.New("geometrypages: invalid source geometry")
	}
	if len(src.Skin) > 0 {
		if len(src.Skin) != nv {
			return nil, errors.New("geometrypages: invalid skin length")
		}
		for _, inf := range src.Skin {
			if !validInfluence(inf) {
				return nil, errors.New("geometrypages: invalid skin influence")
			}
		}
	}
	for _, t := range src.Morphs {
		n := len(t.Vertices)
		for j, index := range t.Vertices {
			if uint64(index) >= uint64(nv) || j > 0 && index <= t.Vertices[j-1] {
				return nil, errors.New("geometrypages: invalid morph index")
			}
		}
		for _, channel := range [][][3]float32{t.Position, t.Normal, t.Tangent} {
			if len(channel) != 0 && len(channel) != n {
				return nil, errors.New("geometrypages: invalid morph channel")
			}
			for _, d := range channel {
				for _, x := range d {
					if !finite(x) {
						return nil, errors.New("geometrypages: non-finite morph")
					}
				}
			}
		}
	}
	if pageBytes < 3*(4*uploadStride(src)+4) {
		return nil, errors.New("geometrypages: page cannot hold a single triangle")
	}
	ranges := src.Submeshes
	if len(ranges) == 0 {
		ranges = []gfx.IndexRange{{Count: uint32(len(src.Indices))}}
	}
	if len(materials) > 0 && len(materials) != len(ranges) {
		return nil, errors.New("geometrypages: expected one material per submesh")
	}
	for _, r := range ranges {
		if r.Count == 0 || r.Count%3 != 0 || uint64(r.First)+uint64(r.Count) > uint64(len(src.Indices)) {
			return nil, errors.New("geometrypages: invalid source submesh")
		}
	}
	for _, v := range src.Vertices {
		if !finite(v) {
			return nil, errors.New("geometrypages: non-finite source attribute")
		}
	}
	b := builder{src: src, stride: stride, limit: pageBytes, locked: make([]bool, nv)}
	positions := make(map[mgl32.Vec3]uint32, nv)
	for i := range nv {
		p := b.pos(uint32(i))
		// Bound the coordinates so renderer-side squared lengths remain finite.
		if !finite(p.Mul(4).Len()) {
			return nil, errors.New("geometrypages: position outside renderer range")
		}
		if j, ok := positions[p]; ok {
			b.locked[j], b.locked[i] = true, true
		} else {
			positions[p] = uint32(i)
		}
	}
	for _, v := range src.Indices {
		if uint64(v) >= uint64(nv) {
			return nil, fmt.Errorf("geometrypages: invalid vertex index %d", v)
		}
	}
	h := &Hierarchy{PageBytes: pageBytes}
	for j, r := range ranges {
		id := gfx.MaterialID(0)
		if len(materials) != 0 {
			id = materials[j]
		}
		tris := make([]triangle, r.Count/3)
		for k := range tris {
			tris[k] = triangle(src.Indices[int(r.First)+3*k:][:3])
		}
		roots := b.partition(tris)
		h.Roots += len(roots)
		for _, root := range roots {
			h.appendTree(&b, root, -1, id)
		}
	}
	return h, nil
}

type builder struct {
	src           *gfx.MeshData
	stride, limit int
	locked        []bool
}

func (b *builder) pos(i uint32) mgl32.Vec3 { return mgl32.Vec3(b.src.Vertices[int(i)*b.stride:][:3]) }

type triangle [3]uint32

type tree struct {
	center      mgl32.Vec3
	radius, err float32
	tris        []triangle
	left, right *tree
}

func (h *Hierarchy) appendTree(b *builder, n *tree, parent int, id gfx.MaterialID) {
	i := len(h.Pages)
	h.Pages = append(h.Pages, Page{Parent: parent, Center: n.center, Radius: n.radius, Error: n.err, Material: id})
	mesh := &gfx.MeshData{Format: b.src.Format, Label: fmt.Sprintf("%s.page.%d", b.src.Label, i), Indices: make([]uint32, 0, len(n.tris)*3)}
	remap := make(map[uint32]uint32)
	for _, tri := range n.tris {
		for _, v := range tri {
			k, ok := remap[v]
			if !ok {
				k = uint32(len(remap))
				remap[v] = k
				if len(b.src.Skin) > 0 {
					mesh.Skin = append(mesh.Skin, b.src.Skin[v])
				}
				start := int(v) * b.stride
				mesh.Vertices = append(mesh.Vertices, b.src.Vertices[start:start+b.stride]...)
			}
			mesh.Indices = append(mesh.Indices, k)
		}
	}
	// Keep target ordinals even on pages without any affected vertices.
	if len(b.src.Morphs) > 0 {
		original := make([]uint32, len(remap))
		for src, dst := range remap {
			original[dst] = src
		}
		mesh.Morphs = make([]gfx.MorphTarget, len(b.src.Morphs))
		for j, t := range b.src.Morphs {
			out := &mesh.Morphs[j]
			for dst, src := range original {
				k, ok := slices.BinarySearch(t.Vertices, src)
				if !ok {
					continue
				}
				out.Vertices = append(out.Vertices, uint32(dst))
				if len(t.Position) > 0 {
					out.Position = append(out.Position, t.Position[k])
				}
				if len(t.Normal) > 0 {
					out.Normal = append(out.Normal, t.Normal[k])
				}
				if len(t.Tangent) > 0 {
					out.Tangent = append(out.Tangent, t.Tangent[k])
				}
			}
		}
	}
	h.meshes = append(h.meshes, mesh)
	if n.left != nil {
		h.appendTree(b, n.left, i, id)
		h.appendTree(b, n.right, i, id)
	}
}

func (b *builder) partition(tris []triangle) []*tree {
	lo := b.pos(tris[0][0])
	hi := lo
	vertices := make(map[uint32]struct{})
	for _, t := range tris {
		for _, i := range t {
			vertices[i] = struct{}{}
			p := b.pos(i)
			for k := range 3 {
				lo[k] = min(lo[k], p[k])
				hi[k] = max(hi[k], p[k])
			}
		}
	}
	center := lo.Add(hi).Mul(.5)
	var extent mgl32.Vec3
	for k := range extent {
		extent[k] = max(hi[k]-center[k], center[k]-lo[k])
	}
	n := &tree{center: center, radius: math.Nextafter32(extent.Len(), math.MaxFloat32)}
	if fits(len(vertices), len(tris), b.limit, uploadStride(b.src)) {
		n.tris = tris
		return []*tree{n}
	}
	axis := 0
	for k := 1; k < 3; k++ {
		if hi[k]-lo[k] > hi[axis]-lo[axis] {
			axis = k
		}
	}
	centroid := func(t triangle) float32 { return b.pos(t[0])[axis] + b.pos(t[1])[axis] + b.pos(t[2])[axis] }
	slices.SortFunc(tris, func(a, c triangle) int {
		if order := cmp.Compare(centroid(a), centroid(c)); order != 0 {
			return order
		}
		return slices.Compare(a[:], c[:])
	})
	split := len(tris) / 2
	left, right := b.partition(tris[:split]), b.partition(tris[split:])
	if len(left) == 1 && len(right) == 1 {
		a, c := left[0], right[0]
		combined := slices.Concat(a.tris, c.tris)
		simplified, err := b.simplify(combined)
		if len(simplified) > 0 {
			n.left, n.right = a, c
			n.tris = simplified
			n.err = max(a.err, c.err) + err
			return []*tree{n}
		}
	}
	return append(left, right...)
}

func fits(nv, nt, limit, stride int) bool {
	return uint64(nv)*4*uint64(stride)+uint64(nt)*12 <= uint64(limit)
}

func validInfluence(inf gfx.Influence) bool {
	var sum float32
	for j, w := range inf.Weights {
		if !(w >= 0 && w <= 1) || inf.Joints[j] >= gfx.MaxPaletteJoints {
			return false
		}
		sum += w
	}
	return sum >= .999 && sum <= 1.001
}

func uploadStride(m *gfx.MeshData) int {
	stride := max(m.Format.Floats(), gfx.MeshFullVertexFloats)
	if len(m.Skin) > 0 {
		stride += 8
	}
	// Worst case per vertex includes sparse masks and word alignment.
	// Transfers are charged at the actual packed size by the streamer.
	for _, t := range m.Morphs {
		switch {
		case len(t.Tangent) > 0:
			stride += 10
		case len(t.Normal) > 0:
			stride += 8
		default:
			stride += 7
		}
	}
	return stride
}
