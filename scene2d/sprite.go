package scene2d

import (
	"fmt"
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// Art describes a linear or sRGB sprite texture and an optional linear
// normal sheet with the same grid. Frame indices advance across rows.
type Art struct {
	Texture, Normal      gfx.TextureID
	Columns, Rows, Frame uint16
	// Angle rotates the sprite about its centre, clockwise in radians.
	Angle float32
}

// Animate selects a frame at absolute playback time, so rewinding and
// skipping updates yield the same image as uninterrupted playback.
func (a *Art) Animate(seconds, fps float64, frames int, loop bool) {
	n := min(int(max(1, a.Columns))*int(max(1, a.Rows)), 65536)
	if frames > 0 {
		n = min(n, frames)
	}
	frame := math.Floor(max(0, seconds) * max(0, fps))
	if loop {
		frame = math.Mod(frame, float64(n))
	}
	a.Frame = uint16(min(float64(n-1), frame))
}

func (a Art) region() (float32, float32, float32, float32) {
	w, h := int(max(a.Columns, 1)), int(max(a.Rows, 1))
	i := int(a.Frame) % (w * h)
	return float32(i%w) / float32(w), float32(i/w) / float32(h), 1 / float32(w), 1 / float32(h)
}

// Bone transforms a cutout about its local pivot. Parents precede children.
// Parent -1 attaches to the root. Sprite -1 creates a transform-only joint.
type Bone struct {
	Parent, Sprite int
	Offset, Pivot  mgl32.Vec2
	Angle          float32
}

func (s *Scene) Pose(bones []Bone, root mgl32.Vec2) error {
	for i, b := range bones {
		if b.Parent >= i || b.Parent < -1 || b.Sprite >= len(s.Sprites) || b.Sprite < -1 {
			return fmt.Errorf("invalid bone %d", i)
		}
	}
	type joint struct {
		p mgl32.Vec2
		a float32
	}
	at := make([]joint, len(bones))
	rotate := func(v mgl32.Vec2, a float32) mgl32.Vec2 {
		sn, cs := math.Sincos(float64(a))
		return mgl32.Vec2{float32(cs)*v[0] - float32(sn)*v[1], float32(sn)*v[0] + float32(cs)*v[1]}
	}
	for i, b := range bones {
		parent := joint{p: root}
		if b.Parent >= 0 {
			parent = at[b.Parent]
		}
		at[i] = joint{parent.p.Add(rotate(b.Offset, parent.a)), parent.a + b.Angle}
		if b.Sprite < 0 {
			continue
		}
		sp := &s.Sprites[b.Sprite]
		half := mgl32.Vec2{sp.Rect.W / 2, sp.Rect.H / 2}
		pos := at[i].p.Add(rotate(half.Sub(b.Pivot), at[i].a)).Sub(half)
		sp.Rect.X, sp.Rect.Y, sp.Art.Angle = pos[0], pos[1], at[i].a
	}
	return nil
}

// Polygon casts a 2D shadow from a closed contour in world coordinates.
type Polygon struct {
	Points []mgl32.Vec2
	Height float32
}

// Grade applies to scene sprites before overlay blending. Values are
// relative adjustments, zero selects the original look.
type Grade struct{ ExposureEV, Contrast, Saturation float32 }

func (s *Scene) camera(sp *Sprite) Camera {
	c := s.Camera
	c.OffsetX -= s.Scroll[0] * sp.Parallax * c.Scale
	c.OffsetY -= s.Scroll[1] * sp.Parallax * c.Scale
	return c
}
