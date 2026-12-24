package render

import (
	"encoding/binary"
	"fmt"
	"math"
	"slices"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// Gaussian is an oriented 3D normal distribution in packet space. Scale
// contains standard deviations in metres. Color is linear RGB and opacity.
// The zero rotation selects the identity.
type Gaussian struct {
	Position, Scale mgl32.Vec3
	Rotation        mgl32.Quat
	Color           mgl32.Vec4
	// SH optionally holds real RGB spherical harmonics in degree-major
	// order, including the DC term. Color then acts as a linear tint.
	SH []mgl32.Vec3
}

func (g Gaussian) billboard() (gfx.Billboard, error) {
	q := g.Rotation
	if q == (mgl32.Quat{}) {
		q = mgl32.QuatIdent()
	}
	if !finite(g.Position[0], g.Position[1], g.Position[2], g.Scale[0], g.Scale[1], g.Scale[2], g.Color[0], g.Color[1], g.Color[2], g.Color[3], q.Len()) ||
		q.Len() < 1e-6 || min(g.Scale[0], g.Scale[1], g.Scale[2]) <= 0 || max(g.Scale[0], g.Scale[1], g.Scale[2]) > 1e10 ||
		min(g.Color[0], g.Color[1], g.Color[2], g.Color[3]) < 0 || g.Color[3] > 1 {
		return gfx.Billboard{}, fmt.Errorf("invalid Gaussian transform, radii or colour")
	}
	q = q.Normalize()
	return gfx.Billboard{Position: g.Position, Center: g.Position, Color: g.Color,
		Right: q.Rotate(mgl32.Vec3{1, 0, 0}), Up: q.Rotate(mgl32.Vec3{0, 1, 0}),
		HalfSize: mgl32.Vec2{g.Scale[0], g.Scale[1]}, GaussianDepth: g.Scale[2]}, nil
}

// AppendGaussians participates in the renderer's per-view transparency
// sort, depth test, fog and HDR passes. A malformed cloud appends nothing.
func AppendGaussians(packet *gfx.FramePacket, cloud []Gaussian) error {
	if packet == nil {
		return fmt.Errorf("render: nil splat packet")
	}
	start, first := len(packet.Billboards), len(packet.GaussianSH)
	packet.Billboards = slices.Grow(packet.Billboards, len(cloud))
	var total uint64
	for i := range cloud {
		total += uint64(len(cloud[i].SH))
	}
	if total+uint64(first) > min(uint64(math.MaxUint32), uint64(math.MaxInt)) {
		return fmt.Errorf("render: too many Gaussian coefficients")
	}
	packet.GaussianSH = slices.Grow(packet.GaussianSH, int(total))
	for i, g := range cloud {
		b, err := g.billboard()
		if err == nil && len(g.SH) > 0 {
			err = validateSH(g.SH)
		}
		if err != nil {
			packet.GaussianSH = packet.GaussianSH[:first]
			packet.Billboards = packet.Billboards[:start]
			return fmt.Errorf("render: splat %d: %w", i, err)
		}
		if b.Color[3] > 0 {
			if len(g.SH) > 0 {
				b.GaussianSH = gfx.IndexRange{First: uint32(len(packet.GaussianSH)), Count: uint32(len(g.SH))}
				packet.GaussianSH = append(packet.GaussianSH, g.SH...)
			}
			packet.Billboards = append(packet.Billboards, b)
		}
	}
	return nil
}

// DecodeSplat reads 32-byte .splat records (little-endian position and
// linear scale, RGBA8, biased quaternion bytes in WXYZ order). The colour
// channels in this interchange format are treated as sRGB.
func DecodeSplat(data []byte) ([]Gaussian, error) {
	if len(data)%32 != 0 {
		return nil, fmt.Errorf("render: truncated .splat record")
	}
	cloud := make([]Gaussian, len(data)/32)
	for i := range cloud {
		b := data[32*i:]
		f := func(j int) float32 { return math.Float32frombits(binary.LittleEndian.Uint32(b[4*j:])) }
		rot := func(j int) float32 { return (float32(b[28+j]) - 128) / 128 }
		g := &cloud[i]
		g.Position = mgl32.Vec3{f(0), f(1), f(2)}
		g.Scale = mgl32.Vec3{f(3), f(4), f(5)}
		g.Rotation = mgl32.Quat{W: rot(0), V: mgl32.Vec3{rot(1), rot(2), rot(3)}}
		if g.Rotation == (mgl32.Quat{}) {
			return nil, fmt.Errorf("render: splat %d has zero quaternion", i)
		}
		g.Rotation = g.Rotation.Normalize()
		for c := range 3 {
			g.Color[c] = splatLinear(float32(b[24+c]) / 255)
		}
		g.Color[3] = float32(b[27]) / 255
		if _, err := g.billboard(); err != nil {
			return nil, fmt.Errorf("render: splat %d: %w", i, err)
		}
	}
	return cloud, nil
}
