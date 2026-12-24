package main

import (
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// bone is a limb of the jointed figure, in its rest pose.
type bone struct {
	parent int
	a, b   vec // from the joint to the tip
	radius float32
}

var skeleton = []bone{
	{-1, vec{0, 1.0, 0}, vec{0, 1.42, 0}, .16},     // 0 trunk
	{0, vec{0, 1.62, 0}, vec{0, 1.72, 0}, .115},    // 1 head
	{0, vec{-.1, .95, 0}, vec{-.12, .53, 0}, .085}, // 2 left thigh
	{2, vec{-.12, .5, 0}, vec{-.12, .1, 0}, .06},   // 3 left shin
	{0, vec{.1, .95, 0}, vec{.12, .53, 0}, .085},   // 4 right thigh
	{4, vec{.12, .5, 0}, vec{.12, .1, 0}, .06},     // 5 right shin
	{0, vec{-.22, 1.42, 0}, vec{-.3, 1.14, 0}, .055},
	{6, vec{-.3, 1.12, 0}, vec{-.33, .84, 0}, .045},
	{0, vec{.22, 1.42, 0}, vec{.3, 1.14, 0}, .055},
	{8, vec{.3, 1.12, 0}, vec{.33, .84, 0}, .045},
	{3, vec{-.12, .05, .0}, vec{-.12, .05, .16}, .05}, // 10 left foot
	{5, vec{.12, .05, .0}, vec{.12, .05, .16}, .05},   // 11 right foot
}

// figureMesh is one skinned mesh with a round limb for every bone.
func figureMesh() *gfx.MeshData {
	const rings, sides = 16, 24
	m := &gfx.MeshData{Label: "figure"}
	for j, b := range skeleton {
		axis := b.b.Sub(b.a).Normalize()
		u := axis.Cross(vec{.3, .1, .9}).Normalize()
		v := axis.Cross(u)
		first := uint32(len(m.Vertices) / 6)
		for i := range rings + 1 {
			// From one pole to the other, with the middle stretched.
			sin, cos := math.Sincos(math.Pi * float64(i) / rings)
			end := b.a
			if i > rings/2 {
				end = b.b
			}
			for k := range sides + 1 {
				s, c := math.Sincos(2 * math.Pi * float64(k) / sides)
				n := axis.Mul(float32(-cos)).Add(u.Mul(float32(sin * c))).Add(v.Mul(float32(sin * s)))
				p := end.Add(n.Mul(b.radius))
				m.Vertices = append(m.Vertices, p[0], p[1], p[2], n[0], n[1], n[2])
				m.Skin = append(m.Skin, gfx.Influence{Joints: [4]uint16{uint16(j)}, Weights: [4]float32{1}})
				if i < rings && k < sides {
					q := first + uint32(i*(sides+1)+k)
					m.Indices = append(m.Indices, q, q+1, q+sides+2, q, q+sides+2, q+sides+1)
				}
			}
		}
	}
	return m
}

// pose turns bones about their joints, by angles about X and Z.
func pose(p *gfx.FramePacket, turn map[int][2]float32) uint32 {
	id, joints := p.AddPalette(len(skeleton))
	for j, b := range skeleton {
		m := mgl32.Translate3D(b.a[0], b.a[1], b.a[2]).Mul4(mgl32.HomogRotate3DX(turn[j][0])).Mul4(mgl32.HomogRotate3DZ(turn[j][1])).
			Mul4(mgl32.Translate3D(-b.a[0], -b.a[1], -b.a[2]))
		if b.parent >= 0 {
			m = joints[b.parent].Mul4(m)
		}
		joints[j] = m
	}
	return id
}

// capsules puts three jointed figures in a room lit by the sky through a
// large opening on the left, on a setting without screen-space ambient
// occlusion: no light has a shadow map to ground them.
func capsules(s *set, p *gfx.FramePacket, on bool) {
	s.eye, s.at, s.fov = vec{.4, 1.7, 4.6}, vec{0, .72, -.6}, .62
	s.room(p)
	add(p, s.m.Cube, s.stone, vec{.6, .58, .55}, vec{1.55, .24, -.7}, vec{.5, .24, .4})
	p.Sun = gfx.DirectionalLight{Direction: vec{.4, -1, -.3}, Color: vec{.055, .06, .07}, Ambient: 5}
	p.Environment.NoAO = true
	for i, f := range []struct {
		at   vec
		yaw  float32
		tone vec
		turn map[int][2]float32
	}{
		{vec{-1.35, 0, -.4}, .5, vec{.72, .42, .3}, map[int][2]float32{2: {-.42}, 3: {.3}, 4: {.3}, 5: {.22}, 10: {.12}, 11: {-.4}, 6: {.4}, 7: {-.5}, 8: {-.4}, 9: {-.6}}},
		{vec{.05, 0, -1.1}, -.2, vec{.4, .5, .62}, map[int][2]float32{6: {0, -.1}, 8: {0, .1}}},
		{vec{1.55, -.41, -.52}, -.45, vec{.62, .6, .4}, map[int][2]float32{2: {-1.5}, 3: {1.5}, 4: {-1.5, .15}, 5: {1.5}, 6: {-.5}, 7: {-.6}, 8: {-.5}, 9: {-.6}}},
	} {
		palette := pose(p, f.turn)
		if f.at[1] == 0 {
			// Stand it on its lowest foot.
			low := float32(1)
			for j, b := range skeleton {
				m := p.Joints[int(p.Palettes[palette-1].First)+j]
				low = min(low, mgl32.TransformCoordinate(b.a, m)[1]-b.radius, mgl32.TransformCoordinate(b.b, m)[1]-b.radius)
			}
			f.at[1] = -low
		}
		at := mgl32.Translate3D(f.at[0], f.at[1], f.at[2]).Mul4(mgl32.HomogRotate3DY(f.yaw))
		p.Instances = append(p.Instances, gfx.Instance{Mesh: s.figures, Material: s.paint, Color: f.tone.Vec4(1), Transform: at, Palette: palette, MotionID: uint64(i + 1)})
		if on {
			p.AddCapsules(s.limbs, palette, at, gfx.Capsule{Light: vec{.42, -.42, -.05}, Angle: .3})
		}
	}
}
