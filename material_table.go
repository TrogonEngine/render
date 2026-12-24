package render

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/trogonengine/core/contracts/gfx"
)

// The material table (Config.MaterialTextures) puts the numbers and the
// pictures of all plain materials in one bind group, with
// gfx.FeatureBindlessTextures. An instance record holds its material's place
// in the table. The opaque pass then changes no group between materials, and
// draws copies of a mesh that differ only in the material with one command.
// The depth and shadow passes join the same copies, as they read nothing of
// a solid material but how it moves.
//
// The table is a second program made from the text of the built-in material.
// It is built in the background, and until it is there, or for a material the
// table does not hold, the ordinary program and group draw the same picture.

const (
	tableShader = "trogon.pbr.table"

	// An instance's probe word keeps the material's place in 16 bits.
	tableMaterials = 1<<16 - 1
	// MaxMaterialTextures is the most pictures a material table can hold.
	MaxMaterialTextures = 1 << 16

	tableEntrySize = gpuMaterialSize + 32
	// Frames without a new material before the group is made again with
	// those that came, and the most frames that it waits.
	tableQuietFrames, tableLateFrames = 4, 30
)

// tableBlock takes the place of the group of material.wgsl.
const tableBlock = `
struct TableMaterial {
    m: Material,
    maps: array<vec4<u32>, 2>, // base, metal and roughness, normal, occlusion; emissive
};
@group(2) @binding(0) var<storage, read> material_table: array<TableMaterial>;
@group(2) @binding(1) var material_maps: binding_array<texture_2d<f32>, MAPS>;
@group(2) @binding(2) var material_sampler: sampler;
var<private> material_slot: u32;
`

// tableClass is what two materials share when one command can draw them.
// Batches sort by it, so that those end up side by side.
type tableClass struct {
	lit  gfx.PipelineKey
	wind gfx.WindBend
}

const (
	maxTableClasses = 1<<15 - 2 // the bits free in groupKey.sub, without
	otherTableClass = 1<<15 - 1 // the materials that are not in the table, which sort last
)

type materialTable struct {
	on       bool // asked for, and the device can
	textures int  // places in the array
	layout   gfx.BindGroupLayoutID
	group    gfx.BindGroupID // 0 until made, or after a picture in it went
	buffer   gfx.BufferID

	data   []byte          // the entries, slot 0 is not used
	held   []gfx.TextureID // the pictures in group
	room   int             // entries the buffer has room for
	free   []uint32        // slots given back
	used   int             // slots in use
	maps   []gfx.TextureID // white where no picture is left
	refs   []int32         // materials that use each place of maps
	places map[gfx.TextureID]uint32
	spare  []uint32 // places given back

	classes map[tableClass]uint16

	added, built uint64 // the last material added, and the last in the group
	quiet, late  int
	source       int // the generation of the built-in program it was made from

	runs  []int32 // for each batch, the end of those that draw with it
	joins int     // batches that one before them draws
	stats MaterialTableStats
}

// MaterialTableStats says what the material table did in the last frame.
type MaterialTableStats struct {
	On                  bool // the device has the feature and the table was asked for
	Materials, Textures int
	Draws, Joined       int // draws of the opaque pass through the table, and batches it saved
	Builds              int // times the bind group was made
}

// MaterialTable returns the state of [Config.MaterialTextures].
func (r *Renderer) MaterialTable() MaterialTableStats {
	s := r.table.stats
	s.On, s.Materials, s.Textures = r.table.on, r.table.used, r.table.pictures()
	return s
}

// tableKey is the pipeline that draws with key through the table.
func tableKey(key gfx.PipelineKey) gfx.PipelineKey {
	key.Shader = tableShader
	return key
}

func (r *Renderer) startTable() error {
	t := &r.table
	n := r.cfg.MaterialTextures
	if n < 0 || n > MaxMaterialTextures {
		return fmt.Errorf("render: MaterialTextures is %d, want 0 to %d", n, MaxMaterialTextures)
	}
	caps := r.dev.Caps()
	if n == 0 || !r.builtins || !caps.Features.Has(gfx.FeatureBindlessTextures) || int(caps.MaxBindlessTextures) < n {
		return nil
	}
	src, ok := r.cache.copyProgram(LitShader)
	if !ok {
		return errors.New("render: the built-in material is not registered")
	}
	text, err := tableSource(src.WGSL, n)
	if err != nil {
		return err
	}
	both := gfx.StageVertex | gfx.StageFragment
	if t.layout, err = r.dev.CreateBindGroupLayout(&gfx.BindGroupLayoutDesc{Label: "material.table", Entries: []gfx.BindingLayout{
		{Binding: 0, Visibility: both, Type: gfx.BindingReadOnlyStorageBuffer, MinBindingSize: tableEntrySize},
		{Binding: 1, Visibility: gfx.StageFragment, Type: gfx.BindingTexture, Sample: gfx.SampleFloat, View: gfx.TextureDim2D, Count: uint32(n)},
		{Binding: 2, Visibility: gfx.StageFragment, Type: gfx.BindingSampler},
	}}); err != nil {
		return err
	}
	src.Name, src.WGSL = tableShader, text
	src.BindGroupLayouts[2] = t.layout
	// Not registerBuiltin: the device's own compiler knows its texture arrays.
	if err := r.cache.register(&src); err != nil {
		return err
	}
	t.on, t.textures = true, n
	t.places = make(map[gfx.TextureID]uint32)
	t.classes = make(map[tableClass]uint16)
	t.data = make([]byte, tableEntrySize)
	return nil
}

var (
	tableUniform = regexp.MustCompile(`\bmaterial\.`)
	tableTexture = regexp.MustCompile(`\b(base_color|metal_rough|normal|occlusion|emissive)_tex\b`)
	tableGroup   = regexp.MustCompile(`(?m)^@group\(2\) @binding\([0-6]\) var(<uniform>)? (material|\w+_tex|material_sampler): .*\n`)
	tableMaps    = map[string]string{
		"base_color_tex": "maps[0].x", "metal_rough_tex": "maps[0].y", "normal_tex": "maps[0].z",
		"occlusion_tex": "maps[0].w", "emissive_tex": "maps[1].x",
	}
)

// tableSource makes the program of the table from the one of the built-in
// material, whose includes are in place. It fails if the lines it changes
// are not there, which a test asks for too.
func tableSource(src string, textures int) (string, error) {
	first := true
	if n := len(tableGroup.FindAllString(src, -1)); n != 7 {
		return "", fmt.Errorf("render: the built-in material has %d bindings, want 7", n)
	}
	src = tableGroup.ReplaceAllStringFunc(src, func(string) string {
		if !first {
			return ""
		}
		first = false
		return "// @table\n"
	})
	for _, e := range [][2]string{
		{"    @location(5) @interpolate(flat) probe: u32,\n", "    @location(9) @interpolate(flat) table_slot: u32,\n"},
		{"    out.probe = in.probe & 255u;\n", "    out.table_slot = material_slot;\n"},
		{") -> LitOut {\n", "    material_slot = (raw.probe >> 8u) & 65535u;\n"},
		{"    // @surface_uv\n", "    material_slot = in.table_slot;\n"},
	} {
		if strings.Count(src, e[0]) != 1 {
			return "", fmt.Errorf("render: the built-in material has changed under material_table.go: %q", e[0])
		}
		src = strings.Replace(src, e[0], e[0]+e[1], 1)
	}
	src = tableUniform.ReplaceAllString(src, "material_table[material_slot].m.")
	src = tableTexture.ReplaceAllStringFunc(src, func(name string) string {
		return "material_maps[material_table[material_slot]." + tableMaps[name] + "]"
	})
	return "enable wgpu_binding_array;\n" + strings.Replace(src, "// @table\n", strings.Replace(tableBlock, "MAPS", strconv.Itoa(textures), 1), 1), nil
}

// pictures counts the places in use. places can be shorter: a picture that
// was destroyed leaves it before the materials that read its place.
func (t *materialTable) pictures() int { return len(t.maps) - len(t.spare) }

// add gives a material its place, if the table can hold it: a solid or cut
// out built-in material that needs no group or pass of its own.
func (t *materialTable) add(r *Renderer, m *material, u *gpuMaterial) {
	if !t.on {
		return
	}
	m.tableClass = otherTableClass
	if m.lit.Shader != LitShader || m.blend || m.neuralGroup != 0 || m.relief != nil || m.extra != 0 ||
		m.strandShadow != 0 || u.UvSets[3]&(8|16) != 0 {
		return
	}
	maps := [5]gfx.TextureID{m.maps.BaseColorTex, m.maps.MetalRoughTex, m.maps.NormalTex, m.maps.OcclusionTex, m.maps.EmissiveTex}
	fresh := 0
	for i, id := range maps {
		// The renderer draws into some pictures, which no group that is
		// bound at the time may hold.
		if r.live.list[id] != nil {
			return
		}
		if _, ok := t.places[id]; !ok && !slices.Contains(maps[:i], id) {
			fresh++
		}
	}
	if t.pictures()+fresh > t.textures || t.used >= tableMaterials {
		return
	}
	var slot uint32
	if n := len(t.free); n > 0 {
		slot, t.free = t.free[n-1], t.free[:n-1]
	} else {
		slot = uint32(len(t.data) / tableEntrySize)
		t.data = append(t.data, make([]byte, tableEntrySize)...)
	}
	t.used++
	entry := t.data[int(slot)*tableEntrySize:][:tableEntrySize]
	u.Encode(entry)
	for i, id := range maps {
		place, ok := t.places[id]
		if !ok {
			if n := len(t.spare); n > 0 {
				place, t.spare = t.spare[n-1], t.spare[:n-1]
				t.maps[place] = id
			} else {
				place = uint32(len(t.maps))
				t.maps, t.refs = append(t.maps, id), append(t.refs, 0)
			}
			t.places[id] = place
		}
		t.refs[place]++
		putU32(entry[gpuMaterialSize+4*i:], place)
		m.tableMaps[i] = place
	}
	class := tableClass{m.lit, m.wind}
	if id, ok := t.classes[class]; ok {
		m.tableClass = id
	} else if len(t.classes) < maxTableClasses {
		m.tableClass = uint16(len(t.classes) + 1)
		t.classes[class] = m.tableClass
	}
	t.added++
	t.quiet = 0
	m.table, m.tableAdded = slot, t.added
	if int(slot) < t.room {
		if r.dev.WriteBuffer(t.buffer, uint64(slot)*tableEntrySize, entry) != nil {
			t.room = 0 // made again with everything in it
		}
	}
}

func (t *materialTable) remove(r *Renderer, m *material) {
	if m.table == 0 {
		return
	}
	for _, place := range m.tableMaps {
		if t.refs[place]--; t.refs[place] == 0 {
			// The group may hold the picture until the next one is made:
			// drop lets go of it when the picture is destroyed. The place
			// forgets it now, as the picture gets another one if it comes
			// back. After drop the place holds white, which has its own.
			if id := t.maps[place]; t.places[id] == place {
				delete(t.places, id)
			}
			t.maps[place] = r.shared.white
			t.spare = append(t.spare, place)
		}
	}
	t.free = append(t.free, m.table)
	t.used--
	m.table = 0
}

// drop is called before a picture is destroyed. The group may not be used
// with it gone, and the next frame makes another.
func (t *materialTable) drop(r *Renderer, id gfx.TextureID) {
	if !t.on {
		return
	}
	if place, ok := t.places[id]; ok {
		t.maps[place] = r.shared.white
		delete(t.places, id)
	}
	// A place can have gone to another picture since the group was made.
	if slices.Contains(t.held, id) {
		r.Defer(t.group.Resource())
		t.group, t.held = 0, t.held[:0]
	}
}

// prepare makes the bind group again when materials came, and finds the
// batches that draw together. It runs once the frame's batches are known.
func (t *materialTable) prepare(r *Renderer) error {
	t.runs, t.joins = t.runs[:0], 0
	if !t.on {
		return nil
	}
	t.stats.Draws, t.stats.Joined = 0, 0
	if t.used == 0 || r.cache.generation(LitShader) != t.source {
		return nil // a developer changed the built-in material: draw that one
	}
	if t.group == 0 || t.room == 0 || t.built != t.added {
		t.quiet++
		t.late++
		if t.group == 0 || t.room == 0 || t.quiet > tableQuietFrames || t.late > tableLateFrames {
			if err := t.make(r); err != nil {
				return err
			}
		}
	}
	n := len(r.batches)
	if cap(t.runs) < n {
		t.runs = make([]int32, n, n+n/2)
	}
	t.runs = t.runs[:n]
	end := int32(n)
	var next *material
	for i := n - 1; i >= 0; i-- {
		m, ok := r.material(r.batches[i].material)
		if !ok || !t.holds(m) {
			m = nil
		}
		if m == nil || next == nil || m.lit != next.lit || m.rate != next.rate || !joinsBatch(&r.batches[i], &r.batches[i+1]) {
			end = int32(i + 1)
		} else {
			t.joins++
		}
		t.runs[i], next = end, m
	}
	return nil
}

func (t *materialTable) holds(m *material) bool {
	return m.table != 0 && m.tableAdded <= t.built
}

// joinsBatch reports whether b goes on where a ends, and draws the same
// triangles directly.
func joinsBatch(a, b *batch) bool {
	return a.mesh == b.mesh && a.submesh == b.submesh && a.lod == b.lod && a.first+a.count == b.first &&
		a.job < 0 && b.job < 0 && a.cameraSlot == 0 && b.cameraSlot == 0 && !a.morphed && !b.morphed &&
		a.mirrored == b.mirrored && a.shadowOnly == b.shadowOnly
}

func (t *materialTable) make(r *Renderer) error {
	n := len(t.data) / tableEntrySize
	if n > t.room {
		room := max(64, t.room)
		for room < n {
			room *= 2
		}
		buffer, err := r.dev.CreateBuffer(&gfx.BufferDesc{Label: "material.table", Size: uint64(room) * tableEntrySize,
			Usage: gfx.BufferStorage | gfx.BufferCopyDst, Tag: gfx.MemUniform})
		if err != nil {
			return fmt.Errorf("render: material table: %w", err)
		}
		r.Defer(t.buffer.Resource())
		t.buffer, t.room = buffer, 0
		if err := r.dev.WriteBuffer(buffer, 0, t.data); err != nil {
			return fmt.Errorf("render: material table: %w", err)
		}
		t.room = room
	}
	group, err := r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "material.table", Layout: t.layout,
		Entries: []gfx.BindGroupEntry{{Binding: 0, Buffer: t.buffer}, {Binding: 2, Sampler: r.shared.matSampler}},
		Arrays:  []gfx.TextureArray{{Binding: 1, Textures: t.maps}}})
	if err != nil {
		return fmt.Errorf("render: material table: %w", err)
	}
	r.Defer(t.group.Resource())
	t.group, t.built, t.quiet, t.late = group, t.added, 0, 0
	t.held = append(t.held[:0], t.maps...)
	t.stats.Builds++
	return nil
}

// draw draws batch i of the opaque pass and those that go with it, and
// returns the first batch after them. ok is false when the ordinary program
// has to draw it.
func (t *materialTable) draw(r *Renderer, i int, m *material, msh *mesh, key gfx.PipelineKey, bound *gfx.PipelineID) (end int, ok bool) {
	if i >= len(t.runs) || !t.holds(m) || key.Shader != LitShader {
		return 0, false
	}
	key = tableKey(key)
	b := r.batches[i]
	if b.mirrored {
		key = mirrorKey(key)
	}
	pipe, state := r.cache.state(key)
	if state != pipeReady {
		if state == pipeMissing {
			r.cache.Request(key)
		}
		return 0, false
	}
	end = int(t.runs[i])
	last := &r.batches[end-1]
	b.count = last.first + last.count - b.first
	c := &r.cmds
	if pipe != *bound {
		c.SetPipeline(pipe)
		c.SetBindGroup(2, t.group)
		*bound = pipe
	}
	// One command has one rate: what fades among the joined needs the full one.
	for j := i + 1; j < end; j++ {
		b.fading = b.fading || r.batches[j].fading
	}
	r.setRate(c, &b, m)
	r.drawBatch(b, msh, drawCulled)
	t.stats.Draws++
	t.stats.Joined += end - i - 1
	return end, true
}

// slot is the material's place, for the instance records.
func (t *materialTable) slot(r *Renderer, id gfx.MaterialID) uint32 {
	if !t.on {
		return 0
	}
	if m, ok := r.material(id); ok {
		return m.table << 8
	}
	return 0
}

// joinDepth adds b to the depth batch prev when the two differ only in
// solid materials that move alike.
func (t *materialTable) joinDepth(r *Renderer, prev, b *batch) bool {
	if !t.on || prev.extraParts != 0 || prev.fading || b.fading || !joinsBatch(prev, b) {
		return false
	}
	x, ok := r.material(prev.material)
	y, found := r.material(b.material)
	if !ok || !found || x.table == 0 || y.table == 0 || x.mask || y.mask || x.wind != y.wind || x.margin != y.margin ||
		x.lit.Cull != y.lit.Cull || x.noCast != y.noCast || x.shadowless != y.shadowless {
		return false
	}
	prev.count += b.count
	return true
}

func (t *materialTable) release(r *Renderer) {
	for _, id := range []gfx.Resource{t.group.Resource(), t.buffer.Resource(), t.layout.Resource()} {
		r.Defer(id)
	}
	*t = materialTable{}
}

// copyProgram returns a registered program with its includes in place, whose
// lists the caller may change.
func (c *pipelineCache) copyProgram(name string) (gfx.ShaderProgram, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.programs[name]
	if p == nil {
		return gfx.ShaderProgram{}, false
	}
	src := p.src
	src.BindGroupLayouts = slices.Clone(src.BindGroupLayouts)
	return src, true
}

func (c *pipelineCache) generation(name string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	if p := c.programs[name]; p != nil {
		return p.gen
	}
	return 0
}
