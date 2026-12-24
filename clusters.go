package render

import (
	"encoding/binary"
	"math"
	"math/bits"
	"slices"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/dynamicgi/photometry"
)

// Clustered lighting (decision 0006, option A). The view's frustum is cut
// into a grid of clusters: clusterTilesX by clusterTilesY screen tiles,
// each cut into clusterSlices depth slices spaced evenly in log depth
// from clusterNear to clusterFar (lights past it fall in the last slice).
// The CPU or GPU bins each light into every cluster its sphere, and a
// spot's cone, may touch, and the opaque shader shades a pixel with only
// its cluster's lights, so a view can have many lights at the cost of the
// few that reach each pixel.
const (
	clusterTilesX = 16
	clusterTilesY = 9
	clusterSlices = 24
	clusterCount  = clusterTilesX * clusterTilesY * clusterSlices
	clusterNear   = 0.1
	clusterFar    = 500
	// clusterLogRange is ln(clusterFar/clusterNear), checked by
	// TestClusterLogRange (math.Log is not a constant).
	clusterLogRange = 8.517193191416238
)

// Each word holds 32 lights. A power-of-two stride keeps a cell in a
// single 64-lane compute group, even for a nonstandard light budget.
func clusterWords(budget int) int {
	return 1 << bits.Len(uint((budget-1)/32))
}

// lightBuffers are the lights of a view or of the probe captures and
// their clusters: storage buffers of the lit pass's bind group, and the
// CPU-side arrays that fill them, reused every frame.
type lightBuffers struct {
	shadowTable               gfx.BufferID
	shadowData                []byte // table contents resident in this view
	words                     int    // u32 masks per cluster
	gpu                       *viewClusterGPU
	onGPU                     bool
	lights, clusters, indices gfx.BufferID

	// Mirrors contain only records successfully written to these buffers.
	residentLights, residentClusters, residentIndices []byte

	lightData   []byte // visible lights followed by unclustered ray lights
	rayOnly     int
	clusterData [clusterCount * 8]byte // word offset and occupancy per cluster
	indexData   []byte                 // light masks, by cluster
	bins        []lightBin             // intersections by selected light slot
	filled      int                    // number of lights in the packed clusters
	dirty       bool                   // packed offsets and indices need rebuilding
	pending     bool                   // a cluster buffer write is still needed

	// The clusters' bounds in view space, for the view set by setView.
	bounded    bool
	view, proj mgl32.Mat4
	bounds     []clusterBounds
}

// The shader indexes lights by slot. A slot's intersections depend only
// on its volume in view space, tile span and the current cluster bounds.
type lightBin struct {
	span           clusterSpan
	reach          volume
	hits           [(clusterCount + 63) / 64]uint64
	occupied       uint64 // one bit per nonempty word
	valid, bounded bool
}

// Hits use 54 words for the 16 × 9 × 24 grid. Remember the nonempty
// words so that tiny lights visit only the regions they affect. The
// storage stays put as lights cross tiles and their spans grow or shrink.
func (bin *lightBin) hit(c int32) {
	word := c >> 6
	bin.hits[word] |= 1 << uint(c&63)
	bin.occupied |= 1 << uint(word)
}

// clusterBounds is a cluster's box in view space. The last slice has no
// far side, and is unbounded.
type clusterBounds struct {
	lo, hi    mgl32.Vec3
	center    mgl32.Vec3
	radius    float32
	unbounded bool
}

// clusterSpan is the box of clusters a light's sphere may touch. The
// zero span is cluster 0 alone: a probe capture's 1x1x1 grid.
type clusterSpan struct{ x0, x1, y0, y1, z0, z1 int32 }

// noClusters returns the span of a light that reaches no part of the view.
func noClusters() clusterSpan { return clusterSpan{x0: 1} }

func (s clusterSpan) empty() bool { return s.x1 < s.x0 || s.y1 < s.y0 || s.z1 < s.z0 }

func (lb *lightBuffers) create(dev gfx.Device, label string, budget int) error {
	lb.words = clusterWords(budget)
	// Reserve the first block of records and visibility masks together.
	// A changing number of visible lamps then only changes the used length.
	slots := min(budget, 128)
	lb.bins = slices.Grow(lb.bins, max(0, slots-len(lb.bins)))
	lb.lightData = slices.Grow(lb.lightData, max(0, slots*gpuLightSize-len(lb.lightData)))
	lb.residentLights = slices.Grow(lb.residentLights[:0], slots*gpuLightSize)
	lb.residentClusters = lb.residentClusters[:0]
	lb.residentIndices = lb.residentIndices[:0]
	lb.pending = true
	var err error
	for _, b := range []struct {
		dst  *gfx.BufferID
		name string
		size uint64
	}{
		{&lb.lights, ".lights", uint64(budget) * gpuLightSize},
		{&lb.clusters, ".clusters", clusterCount * 8},
		{&lb.indices, ".light_index", uint64(clusterCount * lb.words * 4)},
	} {
		if *b.dst, err = dev.CreateBuffer(&gfx.BufferDesc{Label: label + b.name, Size: b.size,
			Usage: gfx.BufferStorage | gfx.BufferCopyDst, Tag: gfx.MemUniform}); err != nil {
			return err
		}
	}
	lb.shadowData = lb.shadowData[:0]
	lb.shadowTable, err = dev.CreateBuffer(&gfx.BufferDesc{Label: label + ".shadow_table", Size: gpuShadowTableSize, Usage: gfx.BufferUniform | gfx.BufferCopyDst, Tag: gfx.MemUniform})
	return err
}

func (lb *lightBuffers) free(r *Renderer) {
	if lb.gpu != nil {
		lb.gpu.free(r)
		lb.gpu = nil
	}
	for _, id := range []*gfx.BufferID{&lb.lights, &lb.clusters, &lb.indices, &lb.shadowTable} {
		if *id != 0 {
			r.Defer(id.Resource())
			*id = 0
		}
	}
}

// reset empties the lights.
func (lb *lightBuffers) reset() {
	lb.lightData = lb.lightData[:0]
	lb.rayOnly = 0
	lb.bounded = false
}

// setView makes add test lights against the clusters of a view, not only
// against their span. Call it after reset. Any projection but a plain
// perspective keeps the spans alone.
func (lb *lightBuffers) setView(view, proj mgl32.Mat4) {
	if proj[11] != -1 || proj[15] != 0 || proj[3] != 0 || proj[7] != 0 || proj[0] == 0 || proj[5] == 0 ||
		proj[1] != 0 || proj[4] != 0 || proj[12] != 0 || proj[13] != 0 {
		return
	}
	lb.bounded, lb.view = true, view
	if lb.bounds != nil && lb.proj == proj {
		return
	}
	if lb.bounds == nil {
		lb.bounds = make([]clusterBounds, clusterCount)
	}
	lb.proj = proj
	for i := range lb.bins {
		lb.bins[i].valid = false
	}
	// A little wider than the cluster, for the rounding of the shader's
	// own choice of cluster.
	const slack = 1e-3
	for z := range clusterSlices {
		d0 := float32(clusterNear*math.Exp(float64(z)/clusterScale)) * (1 - slack)
		d1 := float32(clusterNear*math.Exp(float64(z+1)/clusterScale)) * (1 + slack)
		if z == 0 {
			d0 = 0
		}
		last := z == clusterSlices-1
		if last {
			d1 = math.MaxFloat32 / 16
		}
		for y := range clusterTilesY {
			// Tiles count down from the top; NDC y counts up.
			y0, y1 := sides(proj[5], proj[9], 1-2*float32(y+1)/clusterTilesY-slack, 1-2*float32(y)/clusterTilesY+slack, d0, d1)
			for x := range clusterTilesX {
				x0, x1 := sides(proj[0], proj[8], 2*float32(x)/clusterTilesX-1-slack, 2*float32(x+1)/clusterTilesX-1+slack, d0, d1)
				b := clusterBounds{lo: mgl32.Vec3{x0, y0, -d1}, hi: mgl32.Vec3{x1, y1, -d0}, unbounded: last}
				if !last {
					b.center = b.lo.Add(b.hi).Mul(0.5)
					b.radius = b.hi.Sub(b.center).Len()
				}
				lb.bounds[(z*clusterTilesY+y)*clusterTilesX+x] = b
			}
		}
	}
}

// sides returns how far a tile from ndc a to b spreads on its axis between
// the view distances d0 and d1, under a projection's scale and offset.
func sides(scale, offset, a, b, d0, d1 float32) (lo, hi float32) {
	a, b = (a+offset)/scale, (b+offset)/scale
	if a > b {
		a, b = b, a
	}
	return min(a*d0, a*d1), max(b*d0, b*d1)
}

// volume is the space a light reaches, in view space: a sphere, and for a
// spot or a one-sided area light the cone in it.
type volume struct {
	pos, dir mgl32.Vec3
	reach    float32
	sin, cos float32 // of the cone's half-angle
	spot     bool
}

func lightVolume(l *gfx.Light, view mgl32.Mat4) volume {
	v := volume{pos: view.Mul4x1(l.Position.Vec4(1)).Vec3(), reach: lightReach(l) * 1.001}
	if isArea(l) && !l.TwoSided && l.Type != gfx.LightTube {
		// A one-sided area light lights the half-space in front of it: a
		// cone of 90 degrees around its front.
		front, _, _ := areaFrame(l)
		v.dir = view.Mul4x1(front.Vec4(0)).Vec3().Normalize()
		v.sin, v.cos, v.spot = 1, 0, true
	} else if l.Type == gfx.LightSpot {
		dir := l.Direction
		if dir.Len() == 0 {
			dir = mgl32.Vec3{0, -1, 0}
		}
		_, outer := photometry.SpotCone(l)
		sin, cos := math.Sincos(float64(outer) + 1e-3)
		v.dir = view.Mul4x1(dir.Vec4(0)).Vec3().Normalize()
		v.sin, v.cos, v.spot = float32(sin), float32(cos), true
	}
	return v
}

func axisDistance2(b *clusterBounds, pos float32, axis int) float32 {
	if d := max(b.lo[axis]-pos, pos-b.hi[axis]); d > 0 {
		return d * d
	}
	return 0
}

func (v *volume) coneTouches(b *clusterBounds) bool {
	// The cone against the cluster's bounding sphere.
	to := b.center.Sub(v.pos)
	along := to.Dot(v.dir)
	side := float32(math.Sqrt(float64(max(to.Dot(to)-along*along, 0))))
	return v.cos*side-v.sin*along <= b.radius && along >= -b.radius && along <= v.reach+b.radius
}

func (bin *lightBin) intersect(bounds []clusterBounds) {
	s, v := bin.span, &bin.reach
	clear(bin.hits[:])
	bin.occupied = 0
	r2 := v.reach * v.reach
	for z := s.z0; z <= s.z1; z++ {
		start := z * clusterTilesY * clusterTilesX
		// Within one depth slice each axis interval depends only on
		// the tile along that axis. Reuse its distance across rows.
		var x2 [clusterTilesX]float32
		var z2 float32
		if bin.bounded {
			z2 = axisDistance2(&bounds[start], v.pos[2], 2)
			if z2 > r2 {
				continue
			}
			for x := s.x0; x <= s.x1; x++ {
				x2[x] = axisDistance2(&bounds[start+x], v.pos[0], 0)
			}
		}
		for y := s.y0; y <= s.y1; y++ {
			row := start + y*clusterTilesX
			if !bin.bounded {
				for x := s.x0; x <= s.x1; x++ {
					bin.hit(row + x)
				}
				continue
			}
			y2 := axisDistance2(&bounds[row], v.pos[1], 1)
			if y2+z2 > r2 {
				continue
			}
			for x := s.x0; x <= s.x1; x++ {
				// Match the original x, y, z sum at grazing contacts.
				if x2[x]+y2+z2 > r2 {
					continue
				}
				c := row + x
				if v.spot && !bounds[c].unbounded && !v.coneTouches(&bounds[c]) {
					continue
				}
				bin.hit(c)
			}
		}
	}

}

// add appends a light and the clusters of span it may touch.
func (lb *lightBuffers) add(l *gfx.Light, slot float32, s clusterSpan) {
	var reach volume
	if lb.bounded {
		reach = lightVolume(l, lb.view)
	}
	i := lb.len()
	if i == len(lb.bins) {
		lb.bins = append(lb.bins, lightBin{})
	}
	bin := &lb.bins[i]
	if !bin.valid || bin.span != s || bin.bounded != lb.bounded || bin.reach != reach {
		bin.span, bin.reach, bin.bounded, bin.valid = s, reach, lb.bounded, true
		if !lb.onGPU && !s.empty() {
			bin.intersect(lb.bounds)
		} else {
			bin.occupied = 0
		}
		lb.dirty = true
	}
	lb.appendRecord(l, slot)
}

// Color, intensity and shadow slot can change without moving a light.
func (lb *lightBuffers) appendRecord(l *gfx.Light, slot float32) {
	var g gpuLight
	encodeLight(&g, l, slot)
	n := len(lb.lightData)
	lb.lightData = append(lb.lightData, make([]byte, gpuLightSize)...)
	g.Encode(lb.lightData[n:])
}

// len counts clustered lights. Reflections may also see lights outside the camera.
func (lb *lightBuffers) len() int { return len(lb.lightData)/gpuLightSize - lb.rayOnly }

// clusterGrid returns the frame's cluster fields for a view: the grid,
// and the slice of a view distance d as log(d) * scale + bias.
func clusterGrid() (grid, z mgl32.Vec4) {
	scale := float32(clusterScale)
	return mgl32.Vec4{clusterTilesX, clusterTilesY, clusterSlices, 0},
		mgl32.Vec4{scale, -float32(math.Log(clusterNear)) * scale, 0, 0}
}

// fill packs the selected lights into the same bitsets as the compute
// shader. Scanning occupied words and then set bits, low to high, keeps
// brightest-first order even when every light reaches every cluster.
func (lb *lightBuffers) fill() {
	n := lb.len()
	if lb.indexData == nil {
		if lb.words == 0 {
			lb.words = clusterWords(DefaultLocalLights)
		}
		lb.indexData = []byte{} // headers initialized, no light storage yet
		for c := range clusterCount {
			binary.LittleEndian.PutUint32(lb.clusterData[c*8:], uint32(c*lb.words))
		}
	} else if !lb.dirty && lb.filled == n {
		return
	}
	// The tail after the previous upload already contains zeros.
	clear(lb.indexData)
	if n > 0 && cap(lb.indexData) == 0 {
		lb.indexData = make([]byte, clusterCount*lb.words*4)
	}
	lb.indexData = lb.indexData[:cap(lb.indexData)]
	for c := range clusterCount {
		binary.LittleEndian.PutUint32(lb.clusterData[c*8+4:], 0)
	}
	for k := range lb.bins[:n] {
		// The buffers are little-endian. Set the bit in its byte directly.
		light, word := byte(1<<(k%8)), byte(1<<((k/32)%8))
		bin := &lb.bins[k]
		for words := bin.occupied; words != 0; words &= words - 1 {
			index := bits.TrailingZeros64(words)
			for hits := bin.hits[index]; hits != 0; hits &= hits - 1 {
				c := index*64 + bits.TrailingZeros64(hits)
				lb.indexData[c*lb.words*4+k/8] |= light
				lb.clusterData[c*8+4+k/256] |= word
			}
		}
	}
	// The shader never reads words absent from the header mask. A probe
	// capture, for instance, uses only cell zero.
	end := 0
	for c := clusterCount - 1; c >= 0; c-- {
		if mask := binary.LittleEndian.Uint32(lb.clusterData[c*8+4:]); mask != 0 {
			end = (c*lb.words + bits.Len32(mask)) * 4
			break
		}
	}
	lb.indexData = lb.indexData[:end]
	lb.filled = n
	lb.dirty, lb.pending = false, true
}

// upload writes the arrays to the buffers.
func (lb *lightBuffers) upload(dev gfx.Device) error {
	if lb.gpu != nil && lb.gpu.rank.active {
		return nil
	}
	if err := writeResidentRecords(dev, lb.lights, &lb.residentLights, lb.lightData, gpuLightSize); err != nil {
		return err
	}
	if lb.onGPU || !lb.pending {
		return nil
	}
	if err := writeResidentRecords(dev, lb.indices, &lb.residentIndices, lb.indexData, 4); err != nil {
		return err
	}
	if err := writeResidentRecords(dev, lb.clusters, &lb.residentClusters, lb.clusterData[:], 8); err != nil {
		return err
	}
	lb.pending = false
	return nil
}

// projNear returns a reverse-Z perspective projection's near plane, or
// clusterNear for any other projection.
func projNear(pr mgl32.Mat4) float32 {
	if pr[11] == -1 && pr[10] == 0 && pr[14] > 0 { // PerspectiveReverseZ
		return pr[14]
	}
	return clusterNear
}

// sliceOf returns the depth slice of a view distance.
func sliceOf(d float32) int32 {
	if d <= clusterNear {
		return 0
	}
	s := int32(math.Log(float64(d/clusterNear)) * clusterScale)
	return min(max(s, 0), clusterSlices-1)
}

// clusterScale is the slices per unit of log depth:
// clusterSlices / ln(clusterFar/clusterNear).
const clusterScale = clusterSlices / clusterLogRange

// lightSpan returns the clusters a light's sphere may touch: its depth
// slices, and the screen tiles of its view-space bounding box's corners
// (all tiles if the box crosses the near plane).
func lightSpan(l *gfx.Light, view, proj mgl32.Mat4, near float32) clusterSpan {
	r := lightReach(l)
	c := view.Mul4x1(l.Position.Vec4(1)).Vec3()
	d := -c[2]
	if d+r <= 0 {
		return noClusters() // behind the camera
	}
	s := clusterSpan{z0: sliceOf(d - r), z1: sliceOf(d + r), x1: clusterTilesX - 1, y1: clusterTilesY - 1}
	if d-r <= near {
		return s
	}
	lo := mgl32.Vec2{math.MaxFloat32, math.MaxFloat32}
	hi := mgl32.Vec2{-math.MaxFloat32, -math.MaxFloat32}
	for k := range 8 {
		p := mgl32.Vec4{c[0] + r*float32(k&1*2-1), c[1] + r*float32(k>>1&1*2-1), c[2] + r*float32(k>>2&1*2-1), 1}
		q := proj.Mul4x1(p)
		if q[3] <= 0 {
			return s
		}
		x, y := q[0]/q[3], q[1]/q[3]
		lo = mgl32.Vec2{min(lo[0], x), min(lo[1], y)}
		hi = mgl32.Vec2{max(hi[0], x), max(hi[1], y)}
	}
	if lo[0] > 1 || lo[1] > 1 || hi[0] < -1 || hi[1] < -1 {
		return noClusters() // off screen
	}
	tile := func(ndc float32, n int32) int32 {
		return min(max(int32(math.Floor(float64((ndc*0.5+0.5)*float32(n)))), 0), n-1)
	}
	s.x0, s.x1 = tile(lo[0], clusterTilesX), tile(hi[0], clusterTilesX)
	// Tiles count down from the top; NDC y counts up.
	s.y0, s.y1 = tile(-hi[1], clusterTilesY), tile(-lo[1], clusterTilesY)
	return s
}
