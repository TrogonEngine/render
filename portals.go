package render

import (
	"cmp"
	"math"
	"math/bits"
	"slices"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
)

const (
	portalShader      = "trogon.portal"
	portalDepthShader = "trogon.portal_depth"
	portalAirShader   = "trogon.portal_air"

	// The openings join the depth prepass, so that ambient occlusion, fog
	// and the particles behind them agree on where they are.
	passPortalDepth gfx.PassOrder = 181

	portalStride = 7 * 16

	// portalSkin is how far in front of a clip plane something must reach to
	// be drawn: the other side of a doorway lies in the plane itself.
	portalSkin = 1e-3

	// leastPortal is the smallest side of an opening's view, in pixels.
	leastPortal = 8

	// idlePortalFrames is how long the targets of an opening off the screen
	// are kept.
	idlePortalFrames = 120
)

// viewRole is what a slot of view targets is for.
type viewRole uint8

const (
	roleOutput  viewRole = iota // an image to show or read back
	roleTexture                 // the same, in the format of a view texture
	roleScene                   // the linear scene alone, for a portal
)

func portalKey(depthOnly bool) gfx.PipelineKey {
	k := gfx.PipelineKey{Shader: portalShader, Topology: gfx.TriangleList, Cull: gfx.CullNone,
		Blend: gfx.BlendOpaque, Depth: gfx.ReverseZDepth(true), ColorFormat: hdrFormat}
	if depthOnly {
		k.Shader, k.ColorFormat = portalDepthShader, 0
	}
	return k
}

func portalAirKey() gfx.PipelineKey {
	k := fullscreenKey(portalAirShader, 1, hdrFormat)
	k.Blend = gfx.BlendPremultiplied
	return k
}

func portalVertexLayout() []gfx.VertexBufferLayout {
	l := gfx.VertexBufferLayout{Stride: portalStride, Instance: true}
	for i := range uint32(portalStride / 16) {
		l.Attributes = append(l.Attributes, gfx.VertexAttribute{Format: gfx.VertexFloat32x4, Offset: i * 16, Location: i})
	}
	return []gfx.VertexBufferLayout{l}
}

// portalView is one extra view: what a portal shows in another view.
type portalView struct {
	portal int32
	view   int32 // the view the opening is in
	depth  uint8
	flip   bool
	rect   [4]float32 // the opening in that view, as fractions: left, top, width, height
	jitter mgl32.Vec2 // the outermost view's pixel, in this one's clip space
	root   int32
}

// portalDraw is an opening in a view.
type portalDraw struct {
	view, portal int32
	shows        int32 // the view behind it, or -1
	share        float32
}

type portalState struct {
	own    int        // views of the packet
	views  []gfx.View // them, then one for each entry of extra
	extra  []portalView
	draws  []portalDraw // sorted by view
	order  []int32      // the views to encode, those that others show first
	wait   []bool       // views of the packet left out of this frame
	queue  []portalDraw // scratch
	pixels []float32

	textured   bool // the packet has TargetTexture views
	registered bool
	data       []byte
	resident   []byte
	buf        gfx.BufferID
	cap        int
	blank      gfx.BindGroupID

	last    []gfx.Portal
	version uint64
}

// observe returns a number that changes with the packet's portals.
func (s *portalState) observe(p *gfx.FramePacket) uint64 {
	if !slices.Equal(s.last, p.Portals) {
		s.last = append(s.last[:0], p.Portals...)
		s.version++
	}
	return s.version
}

func (s *portalState) free(r *Renderer) {
	r.Defer(s.buf.Resource())
	r.Defer(s.blank.Resource())
	*s = portalState{}
}

// planViews decides which views this frame draws, in which order, and adds
// the views behind the packet's portals. The caller restores p.Views.
func (r *Renderer) planViews(p *gfx.FramePacket) error {
	s := &r.portals
	s.own = len(p.Views)
	s.extra, s.draws, s.order = s.extra[:0], s.draws[:0], s.order[:0]
	s.wait = slices.Grow(s.wait[:0], s.own)[:s.own]
	clear(s.wait)
	r.stats.Portals = gfx.PortalStats{}
	s.textured = false
	for i := range p.Views {
		s.textured = s.textured || p.Views[i].Target == gfx.TargetTexture
	}
	if !s.textured && len(p.Portals) == 0 {
		for i := range p.Views {
			s.order = append(s.order, int32(i))
		}
		r.trimPortalTargets()
		return nil
	}
	s.views = append(s.views[:0], p.Views...)
	watched := false
	for i := range s.views {
		v := &s.views[i]
		if v.Target != gfx.TargetTexture {
			continue
		}
		t := r.live.list[v.Texture]
		if t == nil || !t.view || !r.builtins {
			s.wait[i] = true
			r.stats.SkippedViews++
			continue
		}
		if v.Width == 0 || v.Height == 0 {
			v.Width, v.Height = t.chain.w, t.chain.h
		}
		s.wait[i] = !t.due(v.Interval, p.Elapsed)
		watched = watched || v.WhenSeen
	}
	if len(p.Portals) > 0 && r.builtins {
		if !s.registered {
			for _, e := range []struct {
				order gfx.PassOrder
				pass  gfx.Pass
			}{{passPortalDepth, portalDepthPass{r}}, {gfx.PassOpaque, portalPass{r}}} {
				if err := r.passes.add(e.order, e.pass); err != nil {
					return err
				}
			}
			s.registered = true
		}
		s.expand(r, p)
	}
	if watched {
		s.hideUnseen(r, p)
	}
	// A view comes after the views it shows, and the extra views were found
	// from the outside in.
	for _, textures := range [...]bool{true, false} {
		mine := func(root int32) bool {
			return !s.wait[root] && (s.views[root].Target == gfx.TargetTexture) == textures
		}
		for k := len(s.extra) - 1; k >= 0; k-- {
			if mine(s.extra[k].root) {
				s.order = append(s.order, int32(s.own+k))
			}
		}
		for i := range s.own {
			if mine(int32(i)) {
				s.order = append(s.order, int32(i))
			}
		}
	}
	r.stats.Portals.Views = len(s.extra)
	p.Views = s.views
	r.trimPortalTargets()
	r.slot(len(s.views)) // no slot moves while the views are encoded
	return s.grow(r)
}

// role returns what view i of the frame draws.
func (s *portalState) role(i int, v *gfx.View) viewRole {
	switch {
	case i >= s.own:
		return roleScene
	case v.Target == gfx.TargetTexture:
		return roleTexture
	}
	return roleOutput
}

// waits reports whether the last frame left view i's texture for later.
func (s *portalState) waits(i int) bool { return i < len(s.wait) && s.wait[i] }

// roomySize rounds n up to an eighth of the power of two below it.
func roomySize(n uint32) uint32 {
	step := uint32(1) << max(bits.Len32(n), 7) >> 4
	return (n + step - 1) / step * step
}

// trimPortalTargets gives back the memory of views behind portals that have
// not been on the screen for a while.
func (r *Renderer) trimPortalTargets() {
	for i := range r.views {
		t := &r.views[i]
		if t.role != roleScene {
			continue
		}
		if i >= r.portals.own && i < r.portals.own+len(r.portals.extra) {
			t.idle = 0
		} else if t.idle++; t.idle == idlePortalFrames {
			r.freeTargets(t, false)
			t.role = roleOutput
		}
	}
}

// outline returns the corners of p's opening and the way it faces.
func portalCorners(p *gfx.Portal) (corners [4]mgl32.Vec3, at, facing mgl32.Vec3, ok bool) {
	at = p.Transform.Col(3).Vec3()
	right, up := p.Transform.Col(0).Vec3(), p.Transform.Col(1).Vec3()
	facing = p.Transform.Col(2).Vec3()
	if !finite(p.Transform[:]...) || !finite(p.Size[:]...) || !(p.Size[0] > 0 && p.Size[1] > 0) || !(right.Len() > 0 && up.Len() > 0 && facing.Len() > 0) {
		return corners, at, facing, false
	}
	right, up, facing = right.Normalize().Mul(p.Size[0]/2), up.Normalize().Mul(p.Size[1]/2), facing.Normalize()
	for i, c := range [4][2]float32{{-1, -1}, {1, -1}, {1, 1}, {-1, 1}} {
		corners[i] = at.Add(right.Mul(c[0])).Add(up.Mul(c[1]))
	}
	return corners, at, facing, true
}

// portalRect returns the part of the view that a flat outline covers, in
// clip space, as the least and greatest x and y.
func portalRect(vp mgl32.Mat4, clip mgl32.Vec4, corners []mgl32.Vec3) (lo, hi mgl32.Vec2, ok bool) {
	var poly, next [12]mgl32.Vec4
	n := 0
	for _, c := range corners {
		poly[n] = c.Vec4(1)
		n++
	}
	cut := func(dist func(mgl32.Vec4) float32) {
		m := 0
		for i := range n {
			a, b := poly[i], poly[(i+1)%n]
			da, db := dist(a), dist(b)
			if da >= 0 {
				next[m] = a
				m++
			}
			if (da >= 0) != (db >= 0) {
				next[m] = a.Add(b.Sub(a).Mul(da / (da - db)))
				m++
			}
		}
		poly, n = next, m
	}
	if clip != (mgl32.Vec4{}) {
		cut(func(p mgl32.Vec4) float32 { return clip.Dot(p) - portalSkin })
	}
	for i := range n {
		poly[i] = vp.Mul4x1(poly[i])
	}
	cut(func(p mgl32.Vec4) float32 { return p[3] - 1e-4 })
	for axis := range 2 {
		cut(func(p mgl32.Vec4) float32 { return p[3] - p[axis] })
		cut(func(p mgl32.Vec4) float32 { return p[3] + p[axis] })
	}
	if n < 3 {
		return lo, hi, false
	}
	lo, hi = mgl32.Vec2{1, 1}, mgl32.Vec2{-1, -1}
	for _, p := range poly[:n] {
		for axis := range 2 {
			v := min(max(p[axis]/p[3], -1), 1)
			lo[axis], hi[axis] = min(lo[axis], v), max(hi[axis], v)
		}
	}
	return lo, hi, lo[0] < hi[0] && lo[1] < hi[1]
}

// size of a view on the screen. A window's is known once it was drawn.
func (r *Renderer) plannedSize(i int, v *gfx.View) (w, h uint32) {
	if v.Target == gfx.TargetSurface && i < len(r.views) && r.views[i].nativeW > 0 {
		return r.views[i].nativeW, r.views[i].nativeH
	}
	return v.Width, v.Height
}

// expand finds the openings of every view and gives the largest of them
// views of their own, the outer ones first.
func (s *portalState) expand(r *Renderer, p *gfx.FramePacket) {
	first, last := 0, s.own
	for depth := uint8(1); first < last && depth <= gfx.MaxPortalDepth+1; depth++ {
		s.queue, s.pixels = s.queue[:0], s.pixels[:0]
		for i := first; i < last; i++ {
			if i < s.own && s.wait[i] {
				continue
			}
			s.openings(r, p, i, depth)
		}
		slices.SortStableFunc(s.queue, func(a, b portalDraw) int { return cmp.Compare(b.share, a.share) })
		first = last
		for _, d := range s.queue {
			d.share = 0
			if d.shows == 0 {
				if len(s.extra) == gfx.MaxPortalViews {
					r.stats.Portals.Dropped++
					d.shows = -1
				} else {
					d.shows, d.share = s.enter(r, p, d, depth), s.fade(p, d)
					last++
				}
			}
			s.draws = append(s.draws, d)
		}
	}
	slices.SortStableFunc(s.draws, func(a, b portalDraw) int { return cmp.Compare(a.view, b.view) })
}

// openings queues the portals of view i. share is how many pixels each has,
// and shows is zero for those that may show a view.
func (s *portalState) openings(r *Renderer, p *gfx.FramePacket, i int, depth uint8) {
	v := &s.views[i]
	w, h := r.plannedSize(i, v)
	if w == 0 || h == 0 {
		return
	}
	vp := v.Proj.Mul4(v.View)
	eye := v.View.Inv().Col(3).Vec3()
	for k := range p.Portals {
		q := &p.Portals[k]
		corners, at, facing, ok := portalCorners(q)
		if !ok {
			continue
		}
		away := facing.Dot(eye.Sub(at))
		if v.Proj[15] != 0 { // parallel rays
			away = facing.Dot(v.View.Row(2).Vec3())
		}
		if away <= 1e-5 {
			continue
		}
		lo, hi, seen := portalRect(vp, v.Clip, corners[:])
		if !seen {
			continue
		}
		d := portalDraw{view: int32(i), portal: int32(k), share: (hi[0] - lo[0]) * (hi[1] - lo[1]) * float32(w) * float32(h)}
		if depth > min(max(q.Depth, 1), gfx.MaxPortalDepth) || q.Range > 0 && at.Sub(eye).Len() > q.Range+q.Size.Len()/2 || !q.Mirror() && !finite(q.Exit[:]...) {
			d.shows = -1
		}
		s.queue = append(s.queue, d)
	}
}

// fade returns how much of its view an opening near the end of its Range
// shows.
func (s *portalState) fade(p *gfx.FramePacket, d portalDraw) float32 {
	q := &p.Portals[d.portal]
	if q.Range <= 0 {
		return 1
	}
	eye := s.views[d.view].View.Inv().Col(3).Vec3()
	far := q.Transform.Col(3).Vec3().Sub(eye).Len()
	return min(max((q.Range-far)/(q.Range*.15), 0), 1)
}

// rigid returns m without its scale.
func rigidPose(m mgl32.Mat4) mgl32.Mat4 {
	for c := range 3 {
		col := m.Col(c)
		if l := col.Vec3().Len(); l > 0 {
			col = col.Mul(1 / l)
		}
		m.SetCol(c, col)
	}
	m.SetCol(3, m.Col(3).Vec3().Vec4(1))
	return m
}

// throughPortal returns the camera behind the opening and the plane it may
// not look back over. A mirror's image is flipped left to right, so that
// the camera is an ordinary one: nothing it draws is inside out.
func throughPortal(q *gfx.Portal, view mgl32.Mat4) (out mgl32.Mat4, clip mgl32.Vec4) {
	in := rigidPose(q.Transform)
	if q.Mirror() {
		n := in.Col(2).Vec3()
		d := -n.Dot(in.Col(3).Vec3())
		reflect := mgl32.Ident4()
		for c := range 3 {
			for row := range 3 {
				reflect[c*4+row] -= 2 * n[c] * n[row]
			}
			reflect[12+c] = -2 * d * n[c]
		}
		return mgl32.Scale3D(-1, 1, 1).Mul4(view).Mul4(reflect), n.Vec4(d)
	}
	exit := rigidPose(q.Exit)
	n := exit.Col(2).Vec3()
	turn := mgl32.Scale3D(-1, 1, -1) // half a turn about Y
	return view.Mul4(in).Mul4(turn).Mul4(exit.Inv()), n.Vec4(-n.Dot(exit.Col(3).Vec3()))
}

// enter adds the view behind an opening and returns its index.
func (s *portalState) enter(r *Renderer, p *gfx.FramePacket, d portalDraw, depth uint8) int32 {
	v := s.views[d.view]
	q := &p.Portals[d.portal]
	corners, _, _, _ := portalCorners(q)
	lo, hi, _ := portalRect(v.Proj.Mul4(v.View), v.Clip, corners[:])
	w, h := r.plannedSize(int(d.view), &v)
	// Whole pixels of the outer view, so that the image needs no filtering.
	pad := float32(0)
	if q.Distortion > 0 || q.Roughness > 0 {
		pad = 16
	}
	span := func(lo, hi float32, size uint32) (from, n float32) {
		full := float32(size)
		a := max(float32(math.Floor(float64((lo+1)/2*full-pad))), 0)
		b := min(float32(math.Ceil(float64((hi+1)/2*full+pad))), full)
		if n = b - a; n < leastPortal {
			n = min(leastPortal, full)
			a = max(min(a, full-n), 0)
		}
		return a, n
	}
	x, cw := span(lo[0], hi[0], w)
	y, ch := span(-hi[1], -lo[1], h)
	full := mgl32.Vec2{float32(w), float32(h)}
	e := portalView{portal: d.portal, view: d.view, depth: depth, flip: q.Mirror(), root: d.view,
		rect: [4]float32{x / full[0], y / full[1], cw / full[0], ch / full[1]}}
	e.jitter = mgl32.Vec2{1, 1}
	if int(d.view) >= s.own {
		outer := s.extra[int(d.view)-s.own]
		e.root, e.jitter = outer.root, outer.jitter
	}
	e.jitter[0] /= e.rect[2]
	e.jitter[1] /= e.rect[3]

	// Narrow the projection to the opening.
	crop := mgl32.Ident4()
	crop[0], crop[5] = 1/e.rect[2], 1/e.rect[3]
	crop[12] = -(2*e.rect[0] + e.rect[2] - 1) / e.rect[2]
	crop[13] = -(1 - 2*e.rect[1] - e.rect[3]) / e.rect[3]
	proj := crop.Mul4(v.Proj)
	view, clip := throughPortal(q, v.View)
	if e.flip {
		flip := mgl32.Scale3D(-1, 1, 1)
		proj = flip.Mul4(proj).Mul4(flip)
		e.jitter[0] = -e.jitter[0]
	}
	scale := min(max(orOne(q.Resolution), .1), 2)
	s.extra = append(s.extra, e)
	s.views = append(s.views, gfx.View{View: view, Proj: proj, Clip: clip, Clear: v.Clear, Optics: v.Optics,
		Width: uint32(math.Ceil(float64(cw * scale))), Height: uint32(math.Ceil(float64(ch * scale))), Lens: gfx.Lens{Origin: v.Lens.Origin}})
	return int32(len(s.views) - 1)
}

// clippedProj is v's projection with the near plane moved to its clip plane.
// Reverse-Z puts depth 1 on that plane and at least 0 at the corners of the
// view, however far: E. Lengyel, "Oblique View Frustum Depth Projection and
// Clipping", 2005.
func clippedProj(v *gfx.View) mgl32.Mat4 {
	if v.Clip == (mgl32.Vec4{}) || !finite(v.Clip[:]...) {
		return v.Proj
	}
	plane := v.View.Inv().Transpose().Mul4x1(v.Clip)
	inv := v.Proj.Inv()
	least := float32(math.Inf(1))
	for _, c := range [4][2]float32{{-1, -1}, {1, -1}, {1, 1}, {-1, 1}} {
		far := inv.Mul4x1(mgl32.Vec4{c[0], c[1], 0, 1})
		if d := plane.Dot(far); d > 0 {
			least = min(least, 1/d)
		}
	}
	if !finite(least) {
		return v.Proj // the whole view is on the wrong side: it draws nothing useful
	}
	proj := v.Proj
	w := proj.Row(3)
	proj.SetRow(2, w.Sub(plane.Mul(least)))
	return proj
}

// hideUnseen drops the views whose texture nothing on the screen shows.
func (s *portalState) hideUnseen(r *Renderer, p *gfx.FramePacket) {
	var frusta []instanceCamera
	roots := make([]int32, 0, len(s.views))
	for i := range s.views {
		root := int32(i)
		if i >= s.own {
			root = s.extra[i-s.own].root
		}
		if s.wait[root] {
			continue
		}
		v := &s.views[i]
		frusta = append(frusta, cameraFrustum(clippedProj(v).Mul4(v.View), false))
		roots = append(roots, root)
	}
	for i := range s.own {
		v := &s.views[i]
		if v.Target != gfx.TargetTexture || !v.WhenSeen || s.wait[i] {
			continue
		}
		if !r.textureSeen(p, v.Texture, func(sphere mgl32.Vec4) bool {
			for k := range frusta {
				if roots[k] != int32(i) && frusta[k].contains(sphere) {
					return true
				}
			}
			return false
		}) {
			s.wait[i] = true
			// Draw as soon as it is seen again.
			r.live.list[v.Texture].drawn = false
		}
	}
}

func (r *Renderer) textureSeen(p *gfx.FramePacket, id gfx.TextureID, visible func(mgl32.Vec4) bool) bool {
	var last gfx.MaterialID
	uses, known := false, false
	for i := range p.Instances {
		in := &p.Instances[i]
		if !known || in.Material != last {
			m, ok := r.material(in.Material)
			last, known, uses = in.Material, true, false
			if ok {
				t := &m.rayMaps
				uses = t.BaseColor == id || t.Emissive == id || t.Normal == id || t.Occlusion == id || t.MetallicRoughness == id
			}
		}
		if !uses {
			continue
		}
		m, ok := r.meshes.Get(meshHandle(in.Mesh))
		if !ok {
			continue
		}
		x, y, z, scale := instanceBounds(&in.Transform, m.center)
		if visible(mgl32.Vec4{x, y, z, m.radius * scale}) {
			return true
		}
	}
	return false
}

// grow makes room for the records of this frame.
func (s *portalState) grow(r *Renderer) error {
	if len(s.draws) <= s.cap {
		return nil
	}
	capacity := max(16, s.cap)
	for capacity < len(s.draws) {
		capacity *= 2
	}
	buf, err := r.dev.CreateBuffer(&gfx.BufferDesc{Label: "portals", Size: uint64(capacity) * portalStride,
		Usage: gfx.BufferVertex | gfx.BufferCopyDst, Tag: gfx.MemInstance})
	if err != nil {
		return err
	}
	r.Defer(s.buf.Resource())
	s.buf, s.cap, s.resident = buf, capacity, s.resident[:0]
	return nil
}

// upload writes a record for each opening of each view, once the size of the
// views behind them is known.
func (s *portalState) upload(r *Renderer, p *gfx.FramePacket) error {
	if len(s.draws) == 0 {
		return nil
	}
	n := len(s.draws) * portalStride
	s.data = slices.Grow(s.data[:0], n)[:n]
	clear(s.data)
	for i, d := range s.draws {
		q := &p.Portals[d.portal]
		pose := rigidPose(q.Transform)
		right, up := pose.Col(0).Vec3().Mul(q.Size[0]/2), pose.Col(1).Vec3().Mul(q.Size[1]/2)
		round := float32(0)
		if q.Round {
			round = 1
		}
		tint := q.Tint
		if tint == (mgl32.Vec3{}) {
			tint = mgl32.Vec3{1, 1, 1}
		}
		face := float32(1)
		if q.Mirror() && q.Fresnel > 0 {
			face = min(q.Fresnel, 1)
		}
		rows := [7]mgl32.Vec4{right.Vec4(round), up.Vec4(1 / orOne(q.NormalScale)), pose.Col(3).Vec3().Vec4(max(q.Distortion, 0)),
			{}, tint.Vec4(0), q.Fallback.Vec4(face), {}}
		if q.Normal == 0 {
			rows[2][3] = 0
		}
		if d.shows >= 0 {
			e := &s.extra[int(d.shows)-s.own]
			rows[3] = mgl32.Vec4{e.rect[0], e.rect[1], 1 / e.rect[2], 1 / e.rect[3]}
			rows[4][3] = portalBlur(q.Roughness) // the shader's, once the levels are drawn
			rows[6] = mgl32.Vec4{1, 1, 0, d.share}
			if e.flip {
				rows[6][2] = 1
			}
			if t := &r.views[d.shows]; rows[4][3] == 0 && t.bw > 0 {
				rows[6][0], rows[6][1] = float32(t.w)/float32(t.bw), float32(t.h)/float32(t.bh)
			}
		}
		if !finite(rows[4][:]...) || !finite(rows[5][:]...) {
			rows[4], rows[5] = mgl32.Vec4{1, 1, 1, 0}, mgl32.Vec4{0, 0, 0, 1}
		}
		for k := range rows {
			putFloats(s.data[i*portalStride+k*16:], rows[k][:])
		}
	}
	return writeResidentRecords(r.dev, s.buf, &s.resident, s.data, portalStride)
}

// portalBlur returns the mip level that blurs an image as wide as roughness
// asks, at the resolution blurs are kept in.
func portalBlur(roughness float32) float32 {
	if !(roughness > 0) {
		return 0
	}
	return max(.01, 6*float32(math.Sqrt(float64(min(roughness, 1)))))
}

// finishPortal adds the air to a view behind an opening, and makes the
// levels that a rough one shows.
func (r *Renderer) finishPortal(ctx *gfx.PassContext, t *viewTargets) error {
	e := &ctx.Packet.Environment
	if e.Fog.Density > 0 || e.Clouds.Density > 0 || r.frame.Daylight[0] > 0 {
		pipe, ok, failed := r.optional(portalAirKey())
		if failed {
			return errBuiltinFailed
		}
		if ok {
			if t.airGroup == 0 {
				b := r.postBindings(t, r.shared.white)
				b.Hdr = r.shared.white // the pass draws into the real one
				var err error
				if t.airGroup, err = r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "portal.air", Layout: r.lay.postPass, Entries: b.entries()}); err != nil {
					return err
				}
			}
			c := ctx.Cmds
			c.BeginPass(gfx.RenderPassDesc{Label: "portal.air", Color: gfx.ColorAttachment{Target: t.hdr, Load: gfx.LoadKeep}, Width: t.w, Height: t.h})
			c.SetPipeline(pipe)
			c.SetBindGroup(0, ctx.FrameGroup)
			c.SetBindGroup(1, t.airGroup)
			c.Draw(3, 1, 0, 0)
			c.EndPass()
		}
	}
	shown := &r.portals.extra[ctx.ViewIndex-r.portals.own]
	if portalBlur(ctx.Packet.Portals[shown.portal].Roughness) == 0 {
		return nil
	}
	w, h := (t.bw+1)/2, (t.bh+1)/2
	if t.blur.w != w || t.blur.h != h {
		t.blur.free(r)
		if err := t.blur.create(r, "portal.blur", w, h, hdrFormat, gfx.MemRenderTarget); err != nil {
			return err
		}
	}
	_, err := t.blur.draw(r, t.hdr, t.w, t.h, t.bw, t.bh)
	return err
}

// shownGroup returns the bind group that shows the view in slot t.
func (r *Renderer) shownGroup(t *viewTargets, q *gfx.Portal) (gfx.BindGroupID, error) {
	src := t.hdr
	if portalBlur(q.Roughness) > 0 {
		src = t.blur.color
	}
	bend := r.shared.flatNormal
	if _, ok := r.textures[q.Normal]; ok {
		bend = q.Normal
	}
	key := [2]gfx.TextureID{src, bend}
	if t.shown != 0 && t.shownKey == key {
		return t.shown, nil
	}
	g, err := r.portalGroup(src, bend)
	if err != nil {
		return 0, err
	}
	r.Defer(t.shown.Resource())
	t.shown, t.shownKey = g, key
	return g, nil
}

func (r *Renderer) portalGroup(src, bend gfx.TextureID) (gfx.BindGroupID, error) {
	b := portalPassBindings{PortalView: src, PortalBend: bend, PortalSampler: r.shared.clampSampler, PortalRepeat: r.shared.matSampler}
	return r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "portal", Layout: r.lay.portalPass, Entries: b.entries()})
}

func (s *portalState) of(view int) []portalDraw {
	from, _ := slices.BinarySearchFunc(s.draws, view, func(d portalDraw, v int) int { return cmp.Compare(int(d.view), v) })
	to := from
	for to < len(s.draws) && int(s.draws[to].view) == view {
		to++
	}
	return s.draws[from:to]
}

// encodePortals draws the openings of the view, in depth alone or with what
// they show.
func (r *Renderer) encodePortals(ctx *gfx.PassContext, key gfx.PipelineKey) error {
	s := &r.portals
	list := s.of(ctx.ViewIndex)
	if len(list) == 0 {
		return nil
	}
	pipe, ok, failed := r.optional(key)
	if failed {
		return errBuiltinFailed
	}
	if !ok {
		r.stats.SkippedDraws += uint64(len(list))
		return nil
	}
	if s.blank == 0 {
		var err error
		if s.blank, err = r.portalGroup(r.shared.white, r.shared.flatNormal); err != nil {
			return err
		}
	}
	first := 0
	for first < len(s.draws) && int(s.draws[first].view) != ctx.ViewIndex {
		first++
	}
	c := ctx.Cmds
	c.SetPipeline(pipe)
	c.SetBindGroup(0, ctx.FrameGroup)
	for i, d := range list {
		group := s.blank
		if key.ColorFormat != 0 && d.shows >= 0 {
			var err error
			if group, err = r.shownGroup(&r.views[d.shows], &ctx.Packet.Portals[d.portal]); err != nil {
				return err
			}
		}
		c.SetBindGroup(groupPortalPass, group)
		c.SetVertexBuffer(0, s.buf, uint64(first+i)*portalStride)
		c.Draw(6, 1, 0, 0)
	}
	return nil
}

type portalDepthPass struct{ r *Renderer }

func (portalDepthPass) Name() string     { return "portal-depth" }
func (portalDepthPass) OwnTargets() bool { return true }

func (p portalDepthPass) Encode(ctx *gfx.PassContext) error {
	if len(p.r.portals.of(ctx.ViewIndex)) == 0 {
		return nil
	}
	c := ctx.Cmds
	c.BeginPass(gfx.RenderPassDesc{Label: "portal-depth", HasDepth: true, Width: ctx.Width, Height: ctx.Height,
		Depth: gfx.DepthAttachment{Target: ctx.DepthTarget, Load: ctx.DepthLoad, Clear: gfx.DepthClearReverseZ}})
	defer c.EndPass()
	ctx.DepthLoad = gfx.LoadKeep
	return p.r.encodePortals(ctx, portalKey(true))
}

type portalPass struct{ r *Renderer }

func (portalPass) Name() string { return "portals" }

func (p portalPass) Encode(ctx *gfx.PassContext) error {
	return p.r.encodePortals(ctx, p.r.sceneKey(portalKey(false), true))
}

// setRole prepares a slot of targets for another use.
func (r *Renderer) setRole(t *viewTargets, role viewRole) {
	if t.role != role {
		r.freeTargets(t, true)
		t.role = role
	}
}

// portalJitter moves an extra view's samples with those of the view it ends
// up in, whose temporal filter then also smooths the image in the opening.
func (r *Renderer) portalJitter(f *gpuFrame, i int) {
	e := &r.portals.extra[i-r.portals.own]
	if int(e.root) >= len(r.views) {
		return
	}
	t := &r.views[e.root]
	h := &t.taa
	if h.last.frame == 0 || h.last.frame+1 != r.stats.Frames+1 || t.nativeW == 0 || t.w == 0 {
		return
	}
	offsets := temporalOffsets()
	o := offsets[h.last.age%uint64(len(offsets))]
	w, height := float32(t.nativeW), float32(t.nativeH)
	upscale := t.w != t.nativeW || t.h != t.nativeH
	if upscale {
		w, height = float32(t.w), float32(t.h)
	}
	j := mgl32.Vec2{o[0] / w / 8 * e.jitter[0], -o[1] / height / 8 * e.jitter[1]}
	if r.msaa() && !upscale {
		j = j.Mul(.25)
	}
	raster, undo := mgl32.Translate3D(j[0], j[1], 0), mgl32.Translate3D(-j[0], -j[1], 0)
	f.Proj, f.ViewProj = raster.Mul4(f.Proj), raster.Mul4(f.ViewProj)
	f.InvProj, f.InvViewProj = f.InvProj.Mul4(undo), f.InvViewProj.Mul4(undo)
}
