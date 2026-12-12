package render

import (
	"encoding/binary"
	"math"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
)

// Clustered lighting (decision 0006, option A). The view's frustum is cut
// into a grid of clusters: clusterTilesX by clusterTilesY screen tiles,
// each cut into clusterSlices depth slices spaced evenly in log depth
// from clusterNear to clusterFar (lights past it fall in the last slice).
// The CPU bins each selected light into every cluster its bounding sphere
// may touch, and the opaque shader shades a pixel with only its
// cluster's lights, so a view can have many lights at the cost of the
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
	// maxClusterIndices bounds the light indices of a view's clusters.
	// Past it, the dimmest lights are left out of the clusters that
	// overflow (counted in LightStats.ClusterOverflow).
	maxClusterIndices = 64 << 10
)

// lightBuffers are the lights of a view or of the probe captures and
// their clusters: storage buffers of the lit pass's bind group, and the
// CPU-side arrays that fill them, reused every frame.
type lightBuffers struct {
	lights, clusters, indices gfx.BufferID

	lightData   []byte                 // gpuLight per light
	counts      []uint32               // lights per cluster, then the write cursor
	clusterData [clusterCount * 8]byte // offset and count per cluster
	indexData   []byte                 // light indices, by cluster
	spans       []clusterSpan          // each light's clusters
}

// clusterSpan is the box of clusters a light's sphere may touch. The
// zero span is cluster 0 alone: a probe capture's 1x1x1 grid.
type clusterSpan struct{ x0, x1, y0, y1, z0, z1 int32 }

// noClusters returns the span of a light that reaches no part of the view.
func noClusters() clusterSpan { return clusterSpan{x0: 1} }

func (s clusterSpan) empty() bool { return s.x1 < s.x0 || s.y1 < s.y0 || s.z1 < s.z0 }

func (lb *lightBuffers) create(dev gfx.Device, label string) error {
	var err error
	for _, b := range []struct {
		dst  *gfx.BufferID
		name string
		size uint64
	}{
		{&lb.lights, ".lights", MaxLights * gpuLightSize},
		{&lb.clusters, ".clusters", clusterCount * 8},
		{&lb.indices, ".light_index", maxClusterIndices * 4},
	} {
		if *b.dst, err = dev.CreateBuffer(&gfx.BufferDesc{Label: label + b.name, Size: b.size,
			Usage: gfx.BufferStorage | gfx.BufferCopyDst, Tag: gfx.MemUniform}); err != nil {
			return err
		}
	}
	return nil
}

func (lb *lightBuffers) free(r *Renderer) {
	for _, id := range []*gfx.BufferID{&lb.lights, &lb.clusters, &lb.indices} {
		if *id != 0 {
			r.Defer(id.Resource())
			*id = 0
		}
	}
}

// reset empties the lights.
func (lb *lightBuffers) reset() {
	lb.lightData = lb.lightData[:0]
	lb.spans = lb.spans[:0]
}

// add appends a light and the clusters it may touch.
func (lb *lightBuffers) add(l *gfx.Light, slot float32, span clusterSpan) {
	lb.spans = append(lb.spans, span)
	var g gpuLight
	encodeLight(&g, l, slot)
	n := len(lb.lightData)
	lb.lightData = append(lb.lightData, make([]byte, gpuLightSize)...)
	g.Encode(lb.lightData[n:])
}

// len is the number of lights.
func (lb *lightBuffers) len() int { return len(lb.lightData) / gpuLightSize }

// clusterGrid returns the frame's cluster fields for a view: the grid,
// and the slice of a view distance d as log(d) * scale + bias.
func clusterGrid() (grid, z mgl32.Vec4) {
	scale := float32(clusterScale)
	return mgl32.Vec4{clusterTilesX, clusterTilesY, clusterSlices, 0},
		mgl32.Vec4{scale, -float32(math.Log(clusterNear)) * scale, 0, 0}
}

// fill turns the spans into per-cluster offsets and light indices, in
// light order (brightest first), so an overflow drops the dimmest.
func (lb *lightBuffers) fill() int {
	if cap(lb.counts) < clusterCount {
		lb.counts = make([]uint32, clusterCount)
	}
	counts := lb.counts[:clusterCount]
	clear(counts)
	for _, s := range lb.spans {
		for z := s.z0; z <= s.z1; z++ {
			for y := s.y0; y <= s.y1; y++ {
				row := (z*clusterTilesY + y) * clusterTilesX
				for x := s.x0; x <= s.x1; x++ {
					counts[row+x]++
				}
			}
		}
	}
	// Offsets, capped; counts becomes each cluster's write cursor and
	// ends[c] where its kept entries end.
	overflow := 0
	off := uint32(0)
	for c, n := range counts {
		kept := min(n, maxClusterIndices-off)
		overflow += int(n - kept)
		binary.LittleEndian.PutUint32(lb.clusterData[c*8:], off)
		binary.LittleEndian.PutUint32(lb.clusterData[c*8+4:], kept)
		counts[c] = off
		off += kept
	}
	if cap(lb.indexData) < maxClusterIndices*4 {
		lb.indexData = make([]byte, 0, maxClusterIndices*4)
	}
	lb.indexData = lb.indexData[:off*4]
	for k, s := range lb.spans {
		for z := s.z0; z <= s.z1; z++ {
			for y := s.y0; y <= s.y1; y++ {
				row := (z*clusterTilesY + y) * clusterTilesX
				for x := s.x0; x <= s.x1; x++ {
					c := row + x
					end := binary.LittleEndian.Uint32(lb.clusterData[c*8:]) + binary.LittleEndian.Uint32(lb.clusterData[c*8+4:])
					if counts[c] < end {
						binary.LittleEndian.PutUint32(lb.indexData[counts[c]*4:], uint32(k))
						counts[c]++
					}
				}
			}
		}
	}
	return overflow
}

// upload writes the arrays to the buffers.
func (lb *lightBuffers) upload(dev gfx.Device) error {
	if len(lb.lightData) > 0 {
		if err := dev.WriteBuffer(lb.lights, 0, lb.lightData); err != nil {
			return err
		}
	}
	if len(lb.indexData) > 0 {
		if err := dev.WriteBuffer(lb.indices, 0, lb.indexData); err != nil {
			return err
		}
	}
	return dev.WriteBuffer(lb.clusters, 0, lb.clusterData[:])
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
	r := effectiveRange(l)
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
