package render

import (
	"encoding/binary"
	"slices"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// SetJoint updates a matrix by its index in FramePacket.Joints. All
// submeshes using the joint, including overlapping palettes, share it.
func (s *Scene) SetJoint(index int, matrix mgl32.Mat4) {
	if s.packet.Joints[index] == matrix {
		return
	}
	s.packet.Joints[index] = matrix
	s.version++
	if !s.full {
		s.joints = append(s.joints, index)
	}
}

// Index palette consumers separately from the joint ranges. Many instances
// can share the same palette without multiplying storage by the bone count.
type sceneSkin struct {
	byJoint, byPalette []int
	ranges, users      []weightLink
}

func (x *sceneSkin) index(p *gfx.FramePacket) {
	x.byJoint = slices.Grow(x.byJoint[:0], len(p.Joints))[:len(p.Joints)]
	x.byPalette = slices.Grow(x.byPalette[:0], len(p.Palettes))[:len(p.Palettes)]
	clear(x.byJoint)
	clear(x.byPalette)
	x.ranges = x.ranges[:0]
	x.users = x.users[:0]
	if len(p.Palettes) == 0 {
		return
	}
	for i, pal := range p.Palettes {
		if uint64(pal.First)+uint64(pal.Count) > uint64(len(p.Joints)) || len(x.ranges)+int(pal.Count) > 4*(len(p.Palettes)+len(p.Joints)) {
			x.byJoint = x.byJoint[:0]
			return
		}
		for k := pal.First; k < pal.First+pal.Count; k++ {
			x.ranges = append(x.ranges, weightLink{i, x.byJoint[k]})
			x.byJoint[k] = len(x.ranges)
		}
	}
	for i := range p.Instances {
		k := p.Instances[i].Palette
		if k == 0 || int(k) > len(p.Palettes) {
			continue
		}
		x.users = append(x.users, weightLink{i, x.byPalette[k-1]})
		x.byPalette[k-1] = len(x.users)
	}
}

func (a *sceneState) patchJoints(r *Renderer, p *gfx.FramePacket) (bool, error) {
	s, x := a.source, &a.skin
	if !a.patchable || s.tail != 0 || len(x.byJoint) != len(p.Joints) || r.animation.gpu {
		return false, nil
	}
	slices.Sort(s.joints)
	s.joints = slices.Compact(s.joints)
	var u instanceUploads
	for _, k := range s.joints {
		for n := x.byJoint[k]; n != 0; n = x.ranges[n-1].next {
			for j := x.byPalette[x.ranges[n-1].instance]; j != 0; j = x.users[j-1].next {
				i := x.users[j-1].instance
				if !s.marked[i] {
					s.marked[i] = true
					s.dirty = append(s.dirty, i)
				}
			}
		}
		if k < gfx.MaxFrameJoints {
			u.add(k*jointStride, (k+1)*jointStride)
		}
	}
	// Preserve gather for dense rewrites, and the endian conversion and
	// allocation checks of the normal path when there is no direct mirror.
	if len(s.joints) > len(p.Joints)/4 || binary.NativeEndian.Uint16([]byte{1, 0}) != 1 || len(r.jointData) != len(p.Joints)*jointStride {
		return true, r.uploadJoints(p)
	}
	data := uploadBytes(p.Joints)
	if err := u.write(r.dev, r.shared.joints, data); err != nil {
		r.jointData = r.jointData[:0]
		return false, err
	}
	for _, span := range u.spans[:u.count] {
		copy(r.jointData[span.start:span.end], data[span.start:span.end])
	}
	return true, nil
}
