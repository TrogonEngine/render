package geometrypages

import (
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"math"
	"math/bits"

	"github.com/trogonengine/core/contracts/gfx"
)

// The table precedes all payloads. Byte lengths include sparse morph
// records so pages remain independently readable. All fields are little endian.
const (
	archiveHeader = 24
	entryBytes    = 48
	maxPages      = 1 << 20
	maxPageBytes  = 64 << 20
)

type archiveEntry struct {
	offset                  int64
	vertices, indices, size int
	format                  gfx.MeshFormat
	checksum                uint32
	skinned                 bool
}

// Archive holds the page directory and a borrow of the source. The owner
// keeps the source open until all streams using it have closed.
type Archive struct {
	Pages            []Page
	Roots, PageBytes int
	source           io.ReaderAt
	entries          []archiveEntry
}

func encodeMesh(m *gfx.MeshData, dst []byte) []byte {
	data := dst[:4*(len(m.Vertices)+len(m.Indices)+6*len(m.Skin))]
	for i, v := range m.Vertices {
		binary.LittleEndian.PutUint32(data[i*4:], math.Float32bits(v))
	}
	b := data[len(m.Vertices)*4:]
	for i, index := range m.Indices {
		binary.LittleEndian.PutUint32(b[i*4:], index)
	}
	b = b[len(m.Indices)*4:]
	for i, inf := range m.Skin {
		for j, w := range inf.Weights {
			binary.LittleEndian.PutUint16(b[i*24+j*2:], inf.Joints[j])
			binary.LittleEndian.PutUint32(b[i*24+8+j*4:], math.Float32bits(w))
		}
	}
	// The low 29 bits hold the sparse vertex count. The high bits mark
	// the three optional delta channels. Keep empty targets in sequence.
	put := binary.LittleEndian.AppendUint32
	data = put(data, uint32(len(m.Morphs)))
	for _, t := range m.Morphs {
		channels := [3][][3]float32{t.Position, t.Normal, t.Tangent}
		header := uint32(len(t.Vertices))
		for j, c := range channels {
			if len(c) > 0 {
				header |= 1 << (29 + j)
			}
		}
		data = put(data, header)
		for _, v := range t.Vertices {
			data = put(data, v)
		}
		for _, c := range channels {
			for _, d := range c {
				for _, x := range d {
					data = put(data, math.Float32bits(x))
				}
			}
		}
	}
	return data
}

// Bake partitions a source mesh once and writes independently readable
// pages. Material references are submesh ordinals, never device handles.
func Bake(w io.Writer, src *gfx.MeshData, pageBytes int) error {
	if w == nil || src == nil || pageBytes > maxPageBytes {
		return errors.New("geometrypages: invalid bake parameters")
	}
	slots := make([]gfx.MaterialID, max(1, len(src.Submeshes)))
	for i := range slots {
		slots[i] = gfx.MaterialID(i)
	}
	h, err := Partition(src, pageBytes, slots)
	if err != nil {
		return err
	}
	if len(h.Pages) > maxPages {
		return errors.New("geometrypages: archive exceeds directory capacity")
	}
	index := make([]byte, archiveHeader+entryBytes*len(h.Pages))
	copy(index, "TRGPAGES")
	put := binary.LittleEndian.PutUint32
	put(index[8:], uint32(len(h.Pages)))
	put(index[12:], uint32(pageBytes))
	put(index[16:], uint32(len(slots)))
	scratch := make([]byte, pageBytes+4)
	for i, p := range h.Pages {
		m := h.meshes[i]
		b := index[archiveHeader+i*entryBytes:]
		put(b, uint32(p.Parent+1))
		put(b[4:], uint32(p.Material))
		for j, v := range p.Center {
			put(b[8+4*j:], math.Float32bits(v))
		}
		put(b[20:], math.Float32bits(p.Radius))
		put(b[24:], math.Float32bits(p.Error))
		format := uint32(m.Format)
		if len(m.Skin) > 0 {
			format |= 1 << 8
		}
		put(b[28:], format)
		put(b[32:], uint32(len(m.Vertices)/m.Format.Floats()))
		put(b[36:], uint32(len(m.Indices)))
		payload := encodeMesh(m, scratch)
		put(b[40:], crc32.ChecksumIEEE(payload))
		put(b[44:], uint32(len(payload)))
	}
	put(index[20:], crc32.ChecksumIEEE(index))
	write := func(data []byte) error {
		n, err := w.Write(data)
		if err == nil && n != len(data) {
			return io.ErrShortWrite
		}
		return err
	}
	if err := write(index); err != nil {
		return err
	}
	for _, mesh := range h.meshes {
		if err := write(encodeMesh(mesh, scratch)); err != nil {
			return err
		}
	}
	return nil
}

// OpenArchive checks the directory without reading vertex or index payloads.
// Supply one material per source submesh, or nil for default shading.
func OpenArchive(src io.ReaderAt, size int64, materials []gfx.MaterialID) (*Archive, error) {
	bad := errors.New("geometrypages: invalid page archive")
	if src == nil || size < archiveHeader {
		return nil, bad
	}
	var head [archiveHeader]byte
	if _, err := src.ReadAt(head[:], 0); err != nil {
		return nil, err
	}
	get := binary.LittleEndian.Uint32
	count, limit, slots := get(head[8:]), get(head[12:]), get(head[16:])
	if string(head[:8]) != "TRGPAGES" || count == 0 || count > maxPages || limit < 156 || limit > maxPageBytes || slots == 0 || slots > count || len(materials) > 0 && len(materials) != int(slots) {
		return nil, bad
	}
	offset := int64(archiveHeader) + int64(count)*entryBytes
	if offset > size {
		return nil, bad
	}
	table := make([]byte, count*entryBytes)
	if _, err := src.ReadAt(table, archiveHeader); err != nil {
		return nil, err
	}
	want := get(head[20:])
	clear(head[20:])
	if crc32.Update(crc32.ChecksumIEEE(head[:]), crc32.IEEETable, table) != want {
		return nil, bad
	}
	a := &Archive{source: src, Pages: make([]Page, count), entries: make([]archiveEntry, count), PageBytes: int(limit)}
	for i := range a.Pages {
		b := table[i*entryBytes:]
		parent, slot, format, nv, ni := get(b), get(b[4:]), get(b[28:]), get(b[32:]), get(b[36:])
		skinned := format&(1<<8) != 0
		format &^= 1 << 8
		fileStride := gfx.MeshFormat(format).Floats()
		gpuStride := max(gfx.MeshFullVertexFloats, fileStride)
		if skinned {
			fileStride += 6
			gpuStride += 8
		}
		if parent > uint32(i) || slot >= slots || format > uint32(gfx.MeshPosNormalUVTangentUV1Color) || nv == 0 || ni == 0 || ni%3 != 0 || uint64(nv)*uint64(gpuStride)+uint64(ni) > uint64(limit)/4 {
			return nil, bad
		}
		p := &a.Pages[i]
		p.Parent = int(parent) - 1
		if parent == 0 {
			a.Roots++
		}
		if len(materials) > 0 {
			p.Material = materials[slot]
		}
		for j := range p.Center {
			p.Center[j] = math.Float32frombits(get(b[8+4*j:]))
		}
		p.Radius, p.Error = math.Float32frombits(get(b[20:])), math.Float32frombits(get(b[24:]))
		if !finite(p.Center.Len()) || !finite(p.Radius) || !finite(p.Error) || p.Radius < 0 || p.Error < 0 {
			return nil, bad
		}
		f := gfx.MeshFormat(format)
		payload := get(b[44:])
		if payload%4 != 0 || payload > 2*limit || uint64(payload)/4 < uint64(nv)*uint64(fileStride)+uint64(ni)+1 {
			return nil, bad
		}
		a.entries[i] = archiveEntry{offset, int(nv), int(ni), int(payload), f, get(b[40:]), skinned}
		offset += int64(payload)
		if offset > size {
			return nil, bad
		}
	}
	if offset != size {
		return nil, bad
	}
	return a, nil
}

// Load reads and validates a single mesh. Different streams may call it
// concurrently. A corrupt detail page never replaces its coarse parent.
func (a *Archive) Load(i int) (*gfx.MeshData, error) {
	if i < 0 || i >= len(a.entries) {
		return nil, fmt.Errorf("geometrypages: no page %d", i)
	}
	e := a.entries[i]
	n := e.vertices * e.format.Floats()
	size := (n + e.indices) * 4
	if e.skinned {
		size += 24 * e.vertices
	}
	raw := make([]byte, e.size)
	if _, err := a.source.ReadAt(raw, e.offset); err != nil {
		return nil, err
	}
	if crc32.ChecksumIEEE(raw) != e.checksum {
		return nil, fmt.Errorf("geometrypages: damaged page %d", i)
	}
	m := &gfx.MeshData{Label: fmt.Sprintf("page.%d", i), Format: e.format, Vertices: make([]float32, n), Indices: make([]uint32, e.indices)}
	for j := range m.Vertices {
		v := math.Float32frombits(binary.LittleEndian.Uint32(raw[4*j:]))
		if !finite(v) {
			return nil, fmt.Errorf("geometrypages: invalid attribute on page %d", i)
		}
		m.Vertices[j] = v
	}
	for j := range m.Indices {
		k := binary.LittleEndian.Uint32(raw[4*(n+j):])
		if k >= uint32(e.vertices) {
			return nil, fmt.Errorf("geometrypages: invalid index on page %d", i)
		}
		m.Indices[j] = k
	}
	if e.skinned {
		m.Skin = make([]gfx.Influence, e.vertices)
		b := raw[(n+e.indices)*4:]
		for i := range m.Skin {
			inf := &m.Skin[i]
			for j := range inf.Weights {
				inf.Joints[j] = binary.LittleEndian.Uint16(b[i*24+j*2:])
				inf.Weights[j] = math.Float32frombits(binary.LittleEndian.Uint32(b[i*24+8+j*4:]))
			}
			if !validInfluence(*inf) {
				return nil, fmt.Errorf("geometrypages: invalid influence on page %d", i)
			}
		}
	}
	if !decodeMorphs(m, e.vertices, raw[size:], a.PageBytes) {
		return nil, fmt.Errorf("geometrypages: invalid morph data on page %d", i)
	}
	return m, nil
}

// Bound every allocation by both the remaining payload and the page budget.
func decodeMorphs(m *gfx.MeshData, n int, data []byte, limit int) bool {
	get := binary.LittleEndian.Uint32
	count := get(data)
	data = data[4:]
	available := (limit/4-len(m.Indices))/n - uploadStride(m)
	if uint64(count)*4 > uint64(len(data)) || uint64(count)*7 > uint64(available) {
		return false
	}
	if count == 0 {
		return len(data) == 0
	}
	m.Morphs = make([]gfx.MorphTarget, count)
	for i := range m.Morphs {
		if len(data) < 4 {
			return false
		}
		header := get(data)
		data = data[4:]
		size := int(header & ((1 << 29) - 1))
		flags := header >> 29
		if size > n || size > len(data)/4/(1+3*bits.OnesCount32(flags)) {
			return false
		}
		if size == 0 {
			continue
		}
		t := &m.Morphs[i]
		t.Vertices = make([]uint32, size)
		for j := range t.Vertices {
			index := get(data)
			if index >= uint32(n) || j > 0 && index <= t.Vertices[j-1] {
				return false
			}
			t.Vertices[j] = index
			data = data[4:]
		}
		for j, channel := range [3]*[][3]float32{&t.Position, &t.Normal, &t.Tangent} {
			if flags&(1<<j) == 0 {
				continue
			}
			values := make([][3]float32, size)
			for k := range values {
				for axis := range 3 {
					x := math.Float32frombits(get(data))
					if !finite(x) {
						return false
					}
					values[k][axis] = x
					data = data[4:]
				}
			}
			*channel = values
		}
	}
	return len(data) == 0 && n*uploadStride(m)+len(m.Indices) <= limit/4
}

// Config selects residency, screen error and the maximum number of detail
// pages in the decode queue. Zero selects synchronous loading.
func (a *Archive) Config(slots int, pixelError float32, decodeAhead int) Config {
	return Config{Pages: a.Pages, Load: a.Load, Slots: slots, PageBytes: a.PageBytes, PixelError: pixelError, DecodeAhead: decodeAhead}
}
