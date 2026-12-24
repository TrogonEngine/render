package render

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"slices"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
)

// Ground tracks ([gfx.FramePacket.TrailStamps]): a map around the camera
// that compute passes press feet and wheels into. It lies at the end of the
// lit pass's table, as that pass has no binding left, and the table grows
// with the first field. Only materials with a [gfx.TrailSurface] read it.

const (
	// DefaultTrailGrid is [Config.TrailGrid] when that is zero.
	DefaultTrailGrid = 1024

	trailTile  = 8   // cells a side of a workgroup
	trailBlock = 16  // cells a side of a block, by which the map moves
	trailMask  = 128 // bytes of the bits before the map
	trailTick  = .25
	// trailWaiting is how many stamps one frame presses. The rest waits.
	trailWaiting = 4096
	trailTiles   = 256 * 255
)

type trailField struct {
	failed        bool
	side          int
	offset        uint32 // in ltc_table, in vec4s
	on            bool
	size          float32
	first         [2]int64 // the first cell in the world
	reset         uint32
	serial        uint64
	seconds       float64
	aged          float64
	origin        [3]float64
	version       uint64     // counts the changes of the map
	depth         []float32  // of the deepest track in each block, at its place in the map
	lo, hi        mgl32.Vec2 // around the blocks with tracks, in the packet's coordinates
	layout        gfx.BindGroupLayoutID
	age, press    gfx.PipelineID
	group         gfx.BindGroupID
	params        gfx.BufferID
	tiles, prints gfx.BufferID
	cmd           gfx.CommandList

	bins  map[uint32][]uint32 // scratch
	order []uint32
	words []uint32
	data  []byte
}

func (t *trailField) free(r *Renderer) {
	r.Defer(t.group.Resource())
	for _, id := range [...]gfx.PipelineID{t.age, t.press} {
		r.Defer(id.Resource())
	}
	r.Defer(t.layout.Resource())
	for _, id := range [...]gfx.BufferID{t.params, t.tiles, t.prints} {
		r.Defer(id.Resource())
	}
	*t = trailField{}
}

// growTrails gives the table room for the map, as growMoon does for the
// moon's shadows.
func (r *Renderer) growTrails(p *gfx.FramePacket) error {
	t := &r.trails
	if t.side != 0 || t.failed || p.Trails.Size == 0 || !r.builtins {
		return nil
	}
	err := t.init(r)
	if err == nil {
		return nil
	}
	t.free(r)
	t.failed = true
	if errors.Is(err, gfx.ErrDeviceLost) {
		return err
	}
	r.log.Warn("render: ground tracks are not drawn", "err", err)
	return nil
}

func (t *trailField) init(r *Renderer) error {
	side := r.cfg.TrailGrid
	if side == 0 {
		side = DefaultTrailGrid
	}
	if side < 128 || side > 4096 || side&(side-1) != 0 {
		return fmt.Errorf("TrailGrid %d is not a power of two from 128 to 4096", side)
	}
	if !r.dev.Caps().Backend.DesktopCompute() {
		return gfx.ErrUnsupported
	}
	if err := r.checkWorkgroup("ground tracks", trailTile, trailTile); err != nil {
		return err
	}
	desc := layoutTrailsCompute()
	var err error
	if t.layout, err = r.dev.CreateBindGroupLayout(&desc); err != nil {
		return err
	}
	if err = r.computePipelines("trails_compute.wgsl", "trails", []gfx.BindGroupLayoutID{t.layout}, map[string]*gfx.PipelineID{
		"cs_trail_age": &t.age, "cs_trail_press": &t.press}); err != nil {
		return err
	}
	s := &r.shared
	ltc, err := appendProjectors(ltcCells(), r.cfg.Projectors)
	if err != nil {
		return err
	}
	head := uint64(len(ltc)+len(s.ground.data)+s.images.bytes()+15)&^15 + trailMask
	size := head + uint64(side*side*8)
	if size > r.cullLimit() {
		return fmt.Errorf("%d cells a side: %w", side, gfx.ErrUnsupported)
	}
	table, err := r.dev.CreateBuffer(&gfx.BufferDesc{Label: "ltc", Size: size, Usage: gfx.BufferStorage | gfx.BufferCopyDst | gfx.BufferCopySrc, Tag: gfx.MemProbe})
	if err != nil {
		return err
	}
	if t.params, err = r.dev.CreateBuffer(&gfx.BufferDesc{Label: "trails", Size: gpuTrailPassSize, Usage: gfx.BufferUniform | gfx.BufferCopyDst, Tag: gfx.MemUniform}); err != nil {
		r.Defer(table.Resource())
		return err
	}
	old := s.ltc
	s.ltc = table
	err = r.dev.WriteBuffer(table, 0, ltc)
	if err == nil && len(s.ground.data) > 0 {
		err = r.dev.WriteBuffer(table, uint64(s.ground.offset)*16, s.ground.data)
	}
	if err == nil {
		err = s.images.upload(r)
	}
	if err != nil {
		s.ltc = old
		r.Defer(table.Resource())
		return err
	}
	r.Defer(old.Resource())
	for i := range r.views {
		r.freeTargets(&r.views[i], false)
	}
	r.views = r.views[:0]
	t.side, t.offset = side, uint32(head/16)
	t.depth = make([]float32, (side/trailBlock)*(side/trailBlock))
	return r.remakeLitGroups()
}

func (t *trailField) cell() float64 { return float64(t.size) / float64(t.side) }

func checkTrails(p *gfx.FramePacket) error {
	f := &p.Trails
	if f.Size == 0 {
		return nil
	}
	if !(f.Size >= 1 && f.Size <= 1000) || !finite(f.Center[:]...) || !finite(f.Fill, f.Level) || f.Fill < 0 || f.Level < 0 ||
		math.IsNaN(f.Seconds) || math.IsInf(f.Seconds, 0) {
		return errors.New("render: invalid field of ground tracks")
	}
	for _, o := range f.Origin {
		if math.IsNaN(o) || math.Abs(o) > 1e9 {
			return errors.New("render: invalid field of ground tracks")
		}
	}
	last := uint64(0)
	for i := range p.TrailStamps {
		s := &p.TrailStamps[i]
		if s.Serial <= last || s.Shape > gfx.TrailFoot || !finite(s.From[:]...) || !finite(s.To[:]...) || !finite(s.Heading) ||
			!(s.Half[0] > 0 && s.Half[0] <= 20) || s.Shape != gfx.TrailRound && !(s.Half[1] > 0 && s.Half[1] <= 20) ||
			!(s.Depth > 0 && s.Depth <= 2) || !(s.Rim >= 0 && s.Rim <= 1) || !(s.Wall >= 0 && s.Wall <= 1000) || !(s.Tread >= 0 && s.Tread <= 100) {
			return fmt.Errorf("render: invalid ground track %d", i)
		}
		last = s.Serial
	}
	return nil
}

// prepare brings the map to the packet, before anything reads it.
func (t *trailField) prepare(r *Renderer, p *gfx.FramePacket) error {
	if err := checkTrails(p); err != nil {
		return err
	}
	if err := r.growTrails(p); err != nil {
		return err
	}
	f := &p.Trails
	if t.side == 0 || f.Size == 0 {
		t.on = false
		return nil
	}
	forget := !t.on || t.size != f.Size || t.reset != f.Reset
	t.on, t.size, t.reset, t.origin = true, f.Size, f.Reset, f.Origin
	cell := t.cell()
	var first [2]int64
	for i, axis := range [2]int{0, 2} {
		corner := (f.Origin[axis]+float64(f.Center[axis]))/cell - float64(t.side)/2
		first[i] = int64(math.Round(corner/trailBlock)) * trailBlock
	}
	move := [2]int64{first[0] - t.first[0], first[1] - t.first[1]}
	if n := int64(t.side); max(move[0], -move[0], move[1], -move[1]) >= n {
		forget = true
	}
	if forget {
		move = [2]int64{}
	}
	if forget || f.Seconds < t.aged {
		t.aged = f.Seconds
	}
	var fill, keep float32 = 0, 1
	if dt := f.Seconds - t.aged; dt >= trailTick {
		if f.Fill > 0 || f.Level > 0 {
			fill, keep = f.Fill*float32(dt), float32(math.Exp(-float64(f.Level)*dt))
		}
		t.aged = f.Seconds
	}
	tracks := t.deepest() > 0
	if forget || first != t.first || fill > 0 || keep < 1 {
		t.moveBlocks(first, forget, fill, keep)
	}
	t.first = first
	params := gpuTrailPass{
		First: [4]int32{int32(first[0]), int32(first[1]), int32(move[0]), int32(move[1])},
		Info:  [4]uint32{t.offset * 4, uint32(t.side)},
		Age:   mgl32.Vec4{fill, keep, float32(cell)},
	}
	if forget {
		params.Info[2] = 1
	}
	aging := forget || move != [2]int64{} || (fill > 0 || keep < 1) && tracks
	tiles, prints := t.bin(p.TrailStamps)
	params.Info[3] = uint32(tiles)
	t.surround()
	if !aging && tiles == 0 {
		return nil
	}
	var data [gpuTrailPassSize]byte
	params.Encode(data[:])
	if err := r.dev.WriteBuffer(t.params, 0, data[:]); err != nil {
		return err
	}
	if err := t.upload(r, prints); err != nil {
		return err
	}
	if err := t.mask(r); err != nil {
		return err
	}
	c := &t.cmd
	c.Reset()
	c.BeginCompute()
	c.SetBindGroup(0, t.group)
	if aging {
		c.SetPipeline(t.age)
		c.Dispatch(uint32(t.side/trailTile), uint32(t.side/trailTile), 1)
	}
	if tiles > 0 {
		c.SetPipeline(t.press)
		c.Dispatch(min(256, uint32(tiles)), uint32(tiles+255)/256, 1)
	}
	c.EndPass()
	index, err := r.dev.Submit(c)
	if err != nil {
		t.on = false // begin again
		return err
	}
	r.last = index
	t.version++
	return nil
}

// moveBlocks keeps the depth of each block in step with the map.
func (t *trailField) moveBlocks(first [2]int64, forget bool, fill, keep float32) {
	n := int64(t.side / trailBlock)
	for z := range n {
		for x := range n {
			at := [2]int64{first[0]/trailBlock + x, first[1]/trailBlock + z}
			d := &t.depth[(at[1]&(n-1))*n+at[0]&(n-1)]
			for i := range at {
				if old := at[i] - t.first[i]/trailBlock; forget || old < 0 || old >= n {
					*d = 0
				}
			}
			*d = max(0, *d*keep-fill)
			if *d < .0003 {
				*d = 0
			}
		}
	}
}

// mask writes which parts of the map hold tracks.
func (t *trailField) mask(r *Renderer) error {
	var bits [trailMask]byte
	n := t.side / trailBlock
	for i, d := range t.depth {
		if d == 0 {
			continue
		}
		// A part may be smaller than a block, or larger.
		x, z := i%n*32, i/n*32
		for pz := z / n; pz*n < z+32; pz++ {
			for px := x / n; px*n < x+32; px++ {
				bits[pz*4+px/8] |= 1 << (px % 8)
			}
		}
	}
	return r.dev.WriteBuffer(r.shared.ltc, uint64(t.offset)*16-trailMask, bits[:])
}

// surround finds the box around all tracks.
func (t *trailField) surround() {
	inf := float32(math.Inf(1))
	t.lo, t.hi = mgl32.Vec2{inf, inf}, mgl32.Vec2{-inf, -inf}
	n := int64(t.side / trailBlock)
	block := t.cell() * trailBlock
	for i, d := range t.depth {
		if d == 0 {
			continue
		}
		at := [2]int64{int64(i) % n, int64(i) / n}
		for k, axis := range [2]int{0, 2} {
			first := t.first[k] / trailBlock
			p := float32(float64(first+(at[k]-first)&(n-1))*block - t.origin[axis])
			t.lo[k], t.hi[k] = min(t.lo[k], p), max(t.hi[k], p+float32(block))
		}
	}
}

func (t *trailField) deepest() float32 { return slices.Max(t.depth) }

// near is the depth of the deepest track within reach of a point.
func (t *trailField) near(at mgl32.Vec3, reach float32) float32 {
	if at[0]+reach < t.lo[0] || at[0]-reach > t.hi[0] || at[2]+reach < t.lo[1] || at[2]-reach > t.hi[1] {
		return 0
	}
	n := t.side / trailBlock
	block := t.cell() * trailBlock
	var lo, hi [2]int
	for i, axis := range [2]int{0, 2} {
		p := (t.origin[axis]+float64(at[axis]))/block - float64(t.first[i]/trailBlock)
		lo[i] = int(max(0, math.Floor(p-float64(reach)/block)))
		hi[i] = int(min(float64(n-1), math.Floor(p+float64(reach)/block)))
	}
	var d float32
	for z := lo[1]; z <= hi[1]; z++ {
		for x := lo[0]; x <= hi[0]; x++ {
			bx, bz := (t.first[0]/trailBlock+int64(x))&int64(n-1), (t.first[1]/trailBlock+int64(z))&int64(n-1)
			d = max(d, t.depth[bz*int64(n)+bx])
		}
	}
	return d
}

// bin sorts the new stamps into tiles. Each tile is written once, with its
// stamps in order, so the result does not depend on how the GPU runs them.
func (t *trailField) bin(stamps []gfx.TrailStamp) (tiles int, prints []gpuTrailPrint) {
	if t.bins == nil {
		t.bins = make(map[uint32][]uint32)
	}
	clear(t.bins)
	t.order = t.order[:0]
	cell := t.cell()
	corner := [2]float64{float64(t.first[0])*cell - t.origin[0], float64(t.first[1])*cell - t.origin[2]}
	count := int64(t.side / trailBlock)
	for i := range stamps {
		s := &stamps[i]
		if s.Serial <= t.serial {
			continue
		}
		if len(prints) == trailWaiting || len(t.order) > trailTiles/2 {
			break
		}
		t.serial = s.Serial
		a := [2]float64{float64(s.From[0]) - corner[0], float64(s.From[2]) - corner[1]}
		b := [2]float64{float64(s.To[0]) - corner[0], float64(s.To[2]) - corner[1]}
		out := float64(s.Half[0])
		if s.Shape != gfx.TrailRound {
			out = float64(s.Half.Len())
		}
		out += 5*max(float64(s.Rim)*1.4, 1.6*cell) + 2*cell
		var lo, hi [2]int
		for k := range 2 {
			lo[k] = int(math.Floor(max(0, (min(a[k], b[k])-out)/cell/trailTile)))
			hi[k] = int(math.Floor(min(float64(t.side/trailTile-1), (max(a[k], b[k])+out)/cell/trailTile)))
		}
		if lo[0] > hi[0] || lo[1] > hi[1] {
			continue
		}
		sin, cos := math.Sincos(float64(s.Heading))
		wall := s.Wall
		if wall == 0 {
			wall = 3
		}
		level := int32(math.Floor((float64(s.To[1]) + t.origin[1]) * 16))
		index := uint32(len(prints))
		prints = append(prints, gpuTrailPrint{Way: mgl32.Vec4{float32(a[0]), float32(a[1]), float32(b[0]), float32(b[1])},
			Turn: mgl32.Vec4{float32(sin), float32(cos), s.Half[0], s.Half[1]}, Press: mgl32.Vec4{s.Depth, s.Rim, wall, s.Tread},
			Kind: [4]uint32{uint32(s.Shape), uint32(level) & 0xffff}})
		reach := out + trailTile*cell*math.Sqrt2/2
		for z := lo[1]; z <= hi[1]; z++ {
			for x := lo[0]; x <= hi[0]; x++ {
				// The middle of the tile must be near the way.
				q := [2]float64{(float64(x) + .5) * trailTile * cell, (float64(z) + .5) * trailTile * cell}
				if wayDistance(a, b, q) > reach {
					continue
				}
				key := uint32(z)<<16 | uint32(x)
				if len(t.bins[key]) == 0 {
					if len(t.order) == trailTiles {
						continue
					}
					t.order = append(t.order, key)
				}
				t.bins[key] = append(t.bins[key], index)
				at := [2]int64{t.first[0]/trailBlock + int64(x*trailTile/trailBlock), t.first[1]/trailBlock + int64(z*trailTile/trailBlock)}
				d := &t.depth[(at[1]&(count-1))*count+at[0]&(count-1)]
				*d = max(*d, s.Depth, s.Rim)
			}
		}
	}
	t.words = t.words[:0]
	end := uint32(0)
	for _, key := range t.order {
		end += uint32(len(t.bins[key]))
		t.words = append(t.words, key, end)
	}
	for _, key := range t.order {
		t.words = append(t.words, t.bins[key]...)
	}
	return len(t.order), prints
}

func wayDistance(a, b, q [2]float64) float64 {
	dx, dy := b[0]-a[0], b[1]-a[1]
	px, py := q[0]-a[0], q[1]-a[1]
	k := 0.0
	if l := dx*dx + dy*dy; l > 1e-12 {
		k = min(1, max(0, (px*dx+py*dy)/l))
	}
	return math.Hypot(px-k*dx, py-k*dy)
}

func (t *trailField) upload(r *Renderer, prints []gpuTrailPrint) error {
	rebind := t.group == 0
	put := func(dst *gfx.BufferID, label string, data []byte) error {
		if *dst == 0 || r.dev.Bytes(dst.Resource()) < uint64(len(data)) {
			id, err := r.dev.CreateBuffer(&gfx.BufferDesc{Label: label, Size: max(4096, uint64(len(data))*2), Usage: gfx.BufferStorage | gfx.BufferCopyDst, Tag: gfx.MemInstance})
			if err != nil {
				return err
			}
			r.Defer(dst.Resource())
			*dst, rebind = id, true
		}
		if len(data) == 0 {
			return nil
		}
		return r.dev.WriteBuffer(*dst, 0, data)
	}
	t.data = t.data[:0]
	for _, w := range t.words {
		t.data = binary.LittleEndian.AppendUint32(t.data, w)
	}
	if err := put(&t.tiles, "trails.tiles", t.data); err != nil {
		return err
	}
	n := len(prints) * gpuTrailPrintSize
	t.data = slices.Grow(t.data[:0], n)[:n]
	for i := range prints {
		prints[i].Encode(t.data[i*gpuTrailPrintSize:])
	}
	if err := put(&t.prints, "trails.prints", t.data); err != nil {
		return err
	}
	if !rebind {
		return nil
	}
	bind := trailsComputeBindings{Trail: t.params, TrailWords: r.shared.ltc, TrailTiles: t.tiles, TrailPrints: t.prints}
	g, err := r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "trails", Layout: t.layout, Entries: bind.entries()})
	if err != nil {
		return err
	}
	r.Defer(t.group.Resource())
	t.group = g
	return nil
}

// place is what shaders need to find the tracks.
func (t *trailField) place() (area mgl32.Vec4, info [4]uint32, look mgl32.Vec4) {
	if !t.on {
		return
	}
	cell := t.cell()
	n := int64(t.side - 1)
	area = mgl32.Vec4{float32(float64(t.first[0])*cell - t.origin[0]), float32(float64(t.first[1])*cell - t.origin[2]), float32(1 / cell)}
	// Levels wrap around after 4096 m, and so may the origin.
	return area, [4]uint32{t.offset, uint32(t.first[0] & n), uint32(t.first[1] & n), uint32(t.side)}, mgl32.Vec4{float32(math.Mod(t.origin[1], 4096))}
}

// trailCode shows the tracks on a surface graph's material.
func trailCode(s *gfx.TrailSurface) (helpers, early, late string) {
	helpers = "#include \"trails.wgsl\"\n"
	early = fmt.Sprintf("let track = trail_at(TrailMap(frame.trail_area,frame.trail_info,frame.trail_look),in.world,%s);\n", wgslFloat(s.Depth))
	// The tint follows how deep the layer is pressed, the loose lumps on the
	// rims keep the colour of the layer.
	late = fmt.Sprintf(`if (track.broken > 0.0) {
    let pressed = track.broken*smoothstep(0.0,1.0,-track.height/%s*2.5);
`, wgslFloat(s.Depth))
	if s.Tint != (mgl32.Vec3{}) {
		late += fmt.Sprintf("    albedo *= mix(vec3<f32>(1.0),vec3<f32>(%s,%s,%s),pressed);\n", wgslFloat(s.Tint[0]), wgslFloat(s.Tint[1]), wgslFloat(s.Tint[2]))
	}
	if s.Roughness > 0 {
		late += fmt.Sprintf("    raw = mix(raw,%s,pressed);\n", wgslFloat(max(s.Roughness, .045)))
	}
	if s.Wetness > 0 {
		late += fmt.Sprintf("    layers.finish.x = max(layers.finish.x,%s*smoothstep(0.35,0.8,-track.height/%s));\n", wgslFloat(s.Wetness), wgslFloat(s.Depth))
	}
	// Far away a pixel covers many cells, and the slope averages out.
	late += `    let step_xz = max(length(track_dx),length(track_dy))*frame.trail_area.z;
    let slope = track.slope*min(1.0,2.0/max(step_xz,0.001));
    n = normalize(vec3<f32>(n.x-slope.x*abs(n.y),n.y,n.z-slope.y*abs(n.y)));
}
`
	return helpers, early, late
}
