// Package geometrypages streams a hierarchy of mesh patches. A complete
// sibling group replaces one coarser patch in a single frame.
package geometrypages

import (
	"container/heap"
	"errors"
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render"
)

// Page describes one mesh in object coordinates. Center and Radius bound
// the entire subtree. Error is the maximum geometric deviation in metres
// from the full resolution mesh. Parent is -1 for each root. Every other
// page references an earlier entry. Children together cover their parent.
type Page struct {
	Parent        int
	Center        mgl32.Vec3
	Radius, Error float32
	Material      gfx.MaterialID
}

type Config struct {
	// UploadTime is a soft deadline checked between staged writes. Zero
	// disables the deadline. One driver call may overrun it.
	UploadTime time.Duration
	// MotionRadius bounds local displacement across all poses of the mesh.
	// Instance material wind is added separately in world units.
	MotionRadius float32
	// GPURequests uses the previous rendered views and opaque depth on desktop GPUs.
	// The first frame draws pinned roots. Requires prewarmed builtins.
	GPURequests bool
	// DecodeAhead enables a background detail reader. Load must be safe to
	// call off the render thread. At most this many reads and decoded pages
	// are outstanding together. Zero loads details synchronously.
	DecodeAhead int
	Pages       []Page
	// Load obtains a single immutable mesh on demand. Roots load synchronously.
	// Mesh storage may still be referenced by the renderer after publication.
	Load func(index int) (*gfx.MeshData, error)
	// Slots bounds the number of live and uploading meshes including all roots.
	// PageBytes bounds each mesh's vertex, index and packed morph buffer payload.
	Slots, PageBytes int
	PixelError       float32
}

// Stats reports this frame. Pending counts requested pages not yet resident.
// Limited counts refinements that could not fit as complete groups.
type Stats struct {
	// Denied counts missing detail pages whose sibling group would exceed
	// available GPU memory. No upload is scheduled until space returns.
	Denied                                                    int
	FeedbackPending                                           bool
	UploadedBytes, Resident, Pending, Drawn, Evicted, Limited int
}

type node struct {
	page        Page
	children    []int
	mesh        gfx.MeshID
	used, split uint64
}

type candidate struct {
	index  int
	pixels float32
}

type queue []candidate

func (q queue) Len() int { return len(q) }
func (q queue) Less(i, j int) bool {
	if q[i].pixels == q[j].pixels {
		return q[i].index < q[j].index
	}
	return q[i].pixels > q[j].pixels
}
func (q queue) Swap(i, j int) { q[i], q[j] = q[j], q[i] }
func (q *queue) Push(v any)   { *q = append(*q, v.(candidate)) }
func (q *queue) Pop() any {
	i := len(*q) - 1
	x := (*q)[i]
	*q = (*q)[:i]
	return x
}

type Stream struct {
	wind          float32
	models        []render.PageModel
	instances     []gfx.Instance
	feedback      *render.PageFeedback
	feedbackReady bool
	pixels        []float32
	decode        *decodeQueue
	r             *render.Renderer
	cfg           Config
	nodes         []node
	roots         []int
	frame         uint64
	// These lists scale with the working set, not the number of source meshes.
	live, want, victims []int
	frontier            queue
	upload              *render.MeshUpload
	loading, remaining  int
}

func finite(x float32) bool { return x >= -math.MaxFloat32 && x <= math.MaxFloat32 }

// New validates the hierarchy and synchronously pins its roots. Fine pages
// are fetched only when the projected error warrants a complete refinement.
func New(r *render.Renderer, c Config) (*Stream, error) {
	if c.UploadTime < 0 || c.MotionRadius < 0 || !finite(c.MotionRadius) || c.DecodeAhead < 0 || c.DecodeAhead > c.Slots || r == nil || len(c.Pages) == 0 || c.Load == nil || c.Slots < 1 || c.PageBytes < 4 || !finite(c.PixelError) || c.PixelError <= 0 {
		return nil, errors.New("geometrypages: invalid config")
	}
	s := &Stream{r: r, cfg: c, nodes: make([]node, len(c.Pages))}
	s.cfg.Pages = nil
	for i, p := range c.Pages {
		if !finite(p.Error) || p.Error < 0 || !finite(p.Radius) || p.Radius < 0 || !finite(p.Center.Len()) || p.Parent >= i || i == 0 && p.Parent != -1 || p.Parent < -1 {
			return nil, fmt.Errorf("geometrypages: invalid page %d", i)
		}
		s.nodes[i].page = p
		if p.Material != 0 {
			s.wind = max(s.wind, r.PageModel(gfx.Instance{Material: p.Material}, 0).MotionRadius)
		}
		if p.Parent == -1 {
			s.roots = append(s.roots, i)
		} else {
			parent := &s.nodes[p.Parent]
			parent.children = append(parent.children, i)
		}
	}
	if c.Slots < len(s.roots) {
		return nil, fmt.Errorf("geometrypages: need at least %d slots to pin all roots", len(s.roots))
	}
	for _, i := range s.roots {
		mesh, _, err := s.load(i)
		if err != nil {
			return nil, errors.Join(err, s.Close())
		}
		s.nodes[i].mesh, err = r.CreateMesh(mesh)
		if err != nil {
			return nil, errors.Join(err, s.Close())
		}
		s.live = append(s.live, i)
	}
	if c.GPURequests {
		bounds := make([]render.PageBound, len(c.Pages))
		for i, p := range c.Pages {
			if len(s.nodes[i].children) > 0 {
				bounds[i] = render.PageBound{Center: p.Center, Radius: p.Radius, Error: p.Error}
			}
		}
		var err error
		s.feedback, err = r.NewPageFeedback(bounds)
		if err != nil {
			return nil, errors.Join(err, s.Close())
		}
		s.pixels = make([]float32, len(bounds))
	}
	if c.DecodeAhead > 0 && len(s.roots) < len(s.nodes) {
		s.decode = newDecodeQueue(min(c.DecodeAhead, len(s.nodes)-len(s.roots)), c.Load)
	}
	return s, nil
}

func (s *Stream) load(i int) (*gfx.MeshData, int, error) {
	load := s.cfg.Load
	if s.decode != nil {
		load = s.decode.take
	}
	m, err := load(i)
	if err != nil {
		return nil, 0, fmt.Errorf("geometrypages: page %d: %w", i, err)
	}
	if m == nil || m.Format > gfx.MeshPosNormalUVTangentUV1Color || len(m.LODs)+len(m.Submeshes) > 0 {
		return nil, 0, fmt.Errorf("geometrypages: page %d needs one mesh without LODs or submeshes", i)
	}
	n := len(m.Vertices) / m.Format.Floats()
	if len(m.Skin) > 0 && len(m.Skin) != n {
		return nil, 0, fmt.Errorf("geometrypages: inconsistent skin on page %d", i)
	}
	stride := uploadStride(m)
	if n > s.cfg.PageBytes/(4*stride) || len(m.Indices) > s.cfg.PageBytes/4-n*stride {
		return nil, 0, fmt.Errorf("geometrypages: page %d exceeds %d bytes", i, s.cfg.PageBytes)
	}
	return m, 4 * (n*stride + len(m.Indices)), nil
}

// Use the nearest extent of the bounding sphere to estimate the error.
// The side-plane tests include the radius projected onto each plane normal.
func projected(p Page, v *gfx.View) float32 {
	c := v.View.Mul4x1(p.Center.Vec4(1))
	z, x, y := -c[2], v.Proj[0], v.Proj[5]
	if z+p.Radius < v.Proj[14] || math.Abs(float64(c[0]*x)) > float64(z)+float64(p.Radius)*math.Hypot(1, float64(x)) ||
		math.Abs(float64(c[1]*y)) > float64(z)+float64(p.Radius)*math.Hypot(1, float64(y)) {
		return 0
	}
	return p.Error * .5 * max(float32(v.Width)*x, float32(v.Height)*y) / max(v.Proj[14], z-p.Radius)
}

func (s *Stream) request(i int, views []gfx.View) {
	n := &s.nodes[i]
	n.used = s.frame
	s.want = append(s.want, i)
	if len(n.children) == 0 {
		return
	}
	var pixels float32
	if len(views) == 0 {
		pixels = math.MaxFloat32
	} else if s.feedback != nil {
		pixels = s.pixels[i]
	} else {
		for _, m := range s.models {
			page := n.page
			page.Center = m.Transform.Mul4x1(page.Center.Vec4(1)).Vec3()
			scale := max(m.Transform.Col(0).Vec3().Len(), m.Transform.Col(1).Vec3().Len(), m.Transform.Col(2).Vec3().Len())
			page.Radius = page.Radius*scale + m.MotionRadius
			page.Error = page.Error*scale + 2*m.MotionRadius
			for j := range views {
				pixels = max(pixels, projected(page, &views[j]))
			}
		}
	}
	if pixels > s.cfg.PixelError {
		heap.Push(&s.frontier, candidate{i, pixels})
	}
}

func (s *Stream) plan(views []gfx.View, st *Stats) {
	s.frame++
	s.want = s.want[:0]
	for _, i := range s.roots {
		s.request(i, views)
	}
	free := s.r.StreamingHeadroom() / uint64(s.cfg.PageBytes)
	for len(s.frontier) > 0 {
		i := heap.Pop(&s.frontier).(candidate).index
		n := &s.nodes[i]
		if len(n.children) > s.cfg.Slots-len(s.want) {
			st.Limited++
			continue
		}
		var missing int
		for _, j := range n.children {
			if s.nodes[j].mesh == 0 && (s.upload == nil || s.loading != j) {
				missing++
			}
		}
		if uint64(missing) > free {
			st.Denied += missing
			st.Limited++
			continue
		}
		free -= uint64(missing)
		n.split = s.frame
		for _, j := range n.children {
			s.request(j, views)
		}
	}
	if s.upload != nil && s.nodes[s.loading].used != s.frame {
		s.upload.Cancel()
		s.upload = nil
	}
}

// Retain unrequested meshes until another upload needs a slot.
func (s *Stream) reserve(st *Stats) error {
	if len(s.live) < s.cfg.Slots {
		return nil
	}
	if len(s.victims) == 0 {
		for _, i := range s.live {
			if s.nodes[i].used != s.frame {
				s.victims = append(s.victims, i)
			}
		}
		slices.SortFunc(s.victims, func(i, j int) int {
			if s.nodes[i].used < s.nodes[j].used {
				return 1
			}
			if s.nodes[i].used > s.nodes[j].used {
				return -1
			}
			return j - i
		})
	}
	last := len(s.victims) - 1
	i := s.victims[last]
	if err := s.r.DestroyMesh(s.nodes[i].mesh); err != nil {
		return err
	}
	s.nodes[i].mesh = 0
	s.victims = s.victims[:last]
	k := slices.Index(s.live, i)
	s.live[k] = s.live[len(s.live)-1]
	s.live = s.live[:len(s.live)-1]
	st.Evicted++
	return nil
}

func (s *Stream) transfer(budget int, st *Stats) error {
	s.victims = s.victims[:0]
	var deadline time.Time
	if s.cfg.UploadTime > 0 {
		deadline = time.Now().Add(s.cfg.UploadTime)
	}
	// Finish a still-wanted partial transfer first. Its priority may have
	// changed since last frame, so start the new queue at the beginning.
	for k := 0; (s.upload != nil || k < len(s.want)) && budget >= 4; {
		if st.UploadedBytes > 0 && !deadline.IsZero() && !time.Now().Before(deadline) {
			break
		}
		if s.upload == nil {
			i := s.want[k]
			k++
			if s.nodes[i].mesh != 0 {
				continue
			}
			if s.decode != nil {
				if _, ok := s.decode.ready[i]; !ok {
					continue
				}
			}
			m, _, err := s.load(i)
			if err != nil {
				return err
			}
			if err = s.reserve(st); err != nil {
				return err
			}
			s.upload, err = s.r.BeginMeshUpload(m)
			if err != nil {
				return err
			}
			s.loading, s.remaining = i, s.upload.Size()
		}
		n := min(budget, s.remaining)
		if !deadline.IsZero() {
			n = min(n, 64<<10)
		}
		id, err := s.upload.Step(n)
		if err != nil {
			s.upload.Cancel()
			s.upload = nil
			return err
		}
		st.UploadedBytes += n
		s.remaining -= n
		budget -= n
		if id == 0 {
			continue
		}
		s.upload = nil
		s.nodes[s.loading].mesh = id
		s.live = append(s.live, s.loading)
	}
	return nil
}

func (s *Stream) draw(p *gfx.FramePacket, i int) {
	n := &s.nodes[i]
	if n.split == s.frame {
		ready := true
		for _, j := range n.children {
			if s.nodes[j].mesh == 0 {
				ready = false
				break
			}
		}
		if ready {
			for _, j := range n.children {
				s.draw(p, j)
			}
			return
		}
	}
	for _, in := range s.instances {
		in.Mesh = n.mesh
		in.Submesh = 0
		if in.Material == 0 {
			in.Material = n.page.Material
		}
		if in.MotionID != 0 {
			// The odd multiplier gives distinct values for all page indices.
			in.MotionID ^= uint64(i+1) * 0x9e3779b97f4a7c15
			if in.MotionID == 0 {
				in.MotionID = uint64(i+1) * 0x9e3779b97f4a7c15
			}
		}
		p.Instances = append(p.Instances, in)
	}
}

// Append selects the highest-error patches across all views and streams
// at most budget bytes (rounded down to four). Call once before Render on
// each fresh packet. A transfer error still appends a complete fallback.
// Retry on the next frame. A zero budget freezes transfers.
func (s *Stream) Append(p *gfx.FramePacket, budget int) (Stats, error) {
	return s.AppendInstances(p, nil, budget)
}

// AppendInstances draws the same hierarchy at several placements. All
// placements share residency and select the finest required detail. The
// templates retain picking, palette, color, fade and material overrides.
// Pass nil for a single identity transform with per-page materials.
func (s *Stream) AppendInstances(p *gfx.FramePacket, instances []gfx.Instance, budget int) (Stats, error) {
	return s.AppendBoundedInstances(p, instances, nil, budget)
}

// AppendBoundedInstances is like AppendInstances with local animation
// displacement in metres per placement. A non-nil slice replaces the
// configured MotionRadius for this call. Material wind is added separately.
func (s *Stream) AppendBoundedInstances(p *gfx.FramePacket, instances []gfx.Instance, radii []float32, budget int) (Stats, error) {
	var st Stats
	if s.r == nil {
		return st, gfx.ErrClosed
	}
	if p == nil || len(p.Views) == 0 || budget < 0 {
		return st, errors.New("geometrypages: need a view and a nonnegative budget")
	}
	for _, v := range p.Views {
		if v.Height == 0 || v.Width == 0 || v.Proj[11] != -1 || v.Proj[10] != 0 ||
			!(v.Proj[0] > 0 && v.Proj[5] > 0 && v.Proj[14] > 0) ||
			!finite(v.Proj[0]+v.Proj[5]+v.Proj[14]) {
			return st, errors.New("geometrypages: expected a reverse-Z perspective view")
		}
	}
	if radii != nil && (len(radii) == 0 || len(radii) != len(instances)) {
		return st, errors.New("geometrypages: expected a motion radius per placement")
	}
	for _, radius := range radii {
		if !finite(radius) || radius < 0 {
			return st, errors.New("geometrypages: expected a finite nonnegative motion radius")
		}
	}
	return s.appendPages(p, p.Views, instances, radii, budget)
}

// AppendFullDetail requests all refinements when a capture supplies its
// camera after extraction. Uploads still obey the byte and slot budgets.
func (s *Stream) AppendFullDetail(p *gfx.FramePacket, budget int) (Stats, error) {
	return s.AppendFullInstances(p, nil, budget)
}

// AppendFullInstances appends repeated meshes before the capture has a camera.
func (s *Stream) AppendFullInstances(p *gfx.FramePacket, instances []gfx.Instance, budget int) (Stats, error) {
	if s.r == nil {
		return Stats{}, gfx.ErrClosed
	}
	if p == nil || budget < 0 {
		return Stats{}, errors.New("geometrypages: expected packet and nonnegative budget")
	}
	return s.appendPages(p, nil, instances, nil, budget)
}

func (s *Stream) appendPages(p *gfx.FramePacket, views []gfx.View, instances []gfx.Instance, radii []float32, budget int) (Stats, error) {
	var st Stats
	s.instances = append(s.instances[:0], instances...)
	if len(s.instances) == 0 {
		s.instances = append(s.instances, gfx.Instance{Transform: mgl32.Ident4(), Color: mgl32.Vec4{1, 1, 1, 1}})
	}
	s.models = s.models[:0]
	for i, in := range s.instances {
		radius := s.cfg.MotionRadius
		if radii != nil {
			radius = radii[i]
		}
		m := s.r.PageModel(in, radius)
		if in.Material == 0 {
			m.MotionRadius += s.wind
		}
		s.models = append(s.models, m)
	}
	var feedbackErr error
	if len(views) > 0 && s.feedback != nil {
		var fresh bool
		fresh, feedbackErr = s.feedback.Poll(s.pixels, s.models)
		if errors.Is(feedbackErr, gfx.ErrUnsupported) {
			// A resize or a larger placement list can exceed device limits
			// after creation. Refine by CPU projection from this frame on.
			feedbackErr = s.feedback.Close()
			s.feedback, s.pixels = nil, nil
		} else {
			s.feedbackReady = s.feedbackReady || fresh
			st.FeedbackPending = !s.feedbackReady || s.feedback.Pending()
		}
	}
	s.plan(views, &st)
	if s.decode != nil {
		s.decode.plan(s)
	}
	err := s.transfer(budget&^3, &st)
	for _, i := range s.want {
		if s.nodes[i].mesh == 0 {
			st.Pending++
		}
	}
	st.Resident = len(s.live)
	start := len(p.Instances)
	for _, i := range s.roots {
		s.draw(p, i)
	}
	st.Drawn = len(p.Instances) - start
	return st, errors.Join(feedbackErr, err)
}

// TrimUnused releases detail meshes not requested for idle consecutive
// Append calls. The last packet's complete selection, all fallback parents
// and pinned roots stay valid. Older packets must no longer be borrowed.
// Use idle=1 under pressure. Zero disables trimming.
func (s *Stream) TrimUnused(idle uint64) (int, error) {
	if s.r == nil {
		return 0, gfx.ErrClosed
	}
	if idle == 0 || s.frame < idle || len(s.live) == len(s.roots) {
		return 0, nil
	}
	var err error
	kept := s.live[:0]
	for _, i := range s.live {
		n := &s.nodes[i]
		if n.page.Parent >= 0 && s.frame-n.used >= idle {
			if e := s.r.DestroyMesh(n.mesh); e == nil {
				n.mesh = 0
				continue
			} else {
				err = errors.Join(err, e)
			}
		}
		kept = append(kept, i)
	}
	evicted := len(s.live) - len(kept)
	s.live = kept
	return evicted, err
}

// Close cancels an outstanding transfer and retires every mesh. Call before
// closing the renderer.
func (s *Stream) Close() error {
	if s.r == nil {
		return nil
	}
	if s.upload != nil {
		s.upload.Cancel()
	}
	if s.decode != nil {
		s.decode.close()
	}
	var err error
	if s.feedback != nil {
		err = s.feedback.Close()
	}
	for _, i := range s.live {
		err = errors.Join(err, s.r.DestroyMesh(s.nodes[i].mesh))
	}
	*s = Stream{}
	return err
}
