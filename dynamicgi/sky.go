package dynamicgi

import (
	"encoding/binary"
	"fmt"
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/core/contracts/gfx/ibl"
)

// skyLighting follows the raster sky capture. The immutable cube's first
// level is incident radiance. Using its irradiance level here would convolve
// the light twice and remove directional detail before visibility testing.
type skyLighting struct {
	gfx.Sky
	cube *ibl.Map
	gain float32
}

func resolveSky(p *gfx.FramePacket, enabled bool, old skyLighting) (skyLighting, error) {
	if !enabled {
		return skyLighting{}, nil
	}
	s := skyLighting{gain: p.Environment.Intensity, cube: p.Environment.IBL}
	if s.gain == 0 {
		s.gain = 1
	}
	if s.gain < 0 || !finite(s.gain) {
		return skyLighting{}, fmt.Errorf("dynamicgi: invalid environment intensity")
	}
	if s.cube != nil {
		if s.cube != old.cube {
			if err := s.cube.Validate(); err != nil {
				return skyLighting{}, fmt.Errorf("dynamicgi: %w", err)
			}
		}
		return s, nil
	}
	s.Sky = p.Environment.Sky
	if s.Sky == (gfx.Sky{}) {
		c := p.Sun.Color.Mul(p.Sun.Ambient)
		s.Zenith, s.Horizon, s.Ground = c, c, c
	}
	for _, c := range [...]mgl32.Vec3{s.Zenith, s.Horizon, s.Ground} {
		if !nonnegative(c.Mul(s.gain)) {
			return skyLighting{}, fmt.Errorf("dynamicgi: invalid sky radiance")
		}
	}
	return s, nil
}

func (s skyLighting) size() uint32 {
	if s.cube == nil {
		return 0
	}
	return s.cube.Size
}

// Match shaders/env.wgsl, including the faster transition below the horizon.
func (s skyLighting) radiance(d mgl32.Vec3) mgl32.Vec3 {
	if s.cube != nil {
		return cubeRadiance(s.cube, d).Mul(s.gain)
	}
	end, t := s.Zenith, d[1]
	if t < 0 {
		end, t = s.Ground, min(-4*t, 1)
	}
	f := float32(math.Sqrt(float64(t)))
	return s.Horizon.Mul(1 - f).Add(end.Mul(f)).Mul(s.gain)
}

// The cube is validated before use. Decode its finite RGB half floats,
// discarding any negative light introduced by image filtering.
func skyHalf(b []byte) float32 {
	h := binary.LittleEndian.Uint16(b)
	if h >= 0x8000 {
		return 0
	}
	if h < 0x400 {
		return float32(h) / (1 << 24)
	}
	return math.Float32frombits((uint32(h) << 13) + (112 << 23))
}

// Inverse of face_dir in shaders/env.wgsl. Clamp the bilinear footprint
// to this face. CPU and GPU use the same tie order along cube edges.
func cubeRadiance(c *ibl.Map, d mgl32.Vec3) mgl32.Vec3 {
	x, y, z := d[0], d[1], d[2]
	major := max(abs(x), abs(y), abs(z))
	face, u, v := 0, -z, -y
	switch major {
	case abs(x):
		if x < 0 {
			face, u = 1, z
		}
	case abs(y):
		face, u, v = 2, x, z
		if y < 0 {
			face, v = 3, -z
		}
	default:
		face, u = 4, x
		if z < 0 {
			face, u = 5, -x
		}
	}
	n := int(c.Size)
	coord := func(a float32) float32 {
		return max(0, min(float32(n-1), (a/major*.5+.5)*float32(n)-.5))
	}
	texel := func(i, j int) mgl32.Vec3 {
		b := c.Specular[0][face][8*(i+j*n):]
		return mgl32.Vec3{skyHalf(b), skyHalf(b[2:]), skyHalf(b[4:])}
	}
	u, v = coord(u), coord(v)
	i, j := int(u), int(v)
	fx, fy := u-float32(i), v-float32(j)
	row := func(y int) mgl32.Vec3 {
		return texel(i, y).Mul(1 - fx).Add(texel(min(i+1, n-1), y).Mul(fx))
	}
	return row(j).Mul(1 - fy).Add(row(min(j+1, n-1)).Mul(fy))
}
