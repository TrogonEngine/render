// Package surfaces builds tileable material sets for the standard PBR shader.
// The colour, relief, roughness and normal maps share the same height field.
package surfaces

import (
	"fmt"
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

type Finish string

const (
	Cobble  Finish = "cobble"
	Clay    Finish = "clay"
	Timber  Finish = "timber"
	Plaster Finish = "plaster"
	Brass   Finish = "brass"
	Slate   Finish = "slate"
	Linen   Finish = "linen"
	Enamel  Finish = "enamel"
)

var Library = [...]Finish{Cobble, Clay, Timber, Plaster, Brass, Slate, Linen, Enamel}

type Set struct{ Color, Packed, Normal gfx.TextureData }

func fract(v float64) float64  { return v - math.Floor(v) }
func byteOf(v float64) byte    { return byte(max(0, min(1, v))*255 + .5) }
func smooth(v float64) float64 { v = min(1, max(0, v)); return v * v * (3 - 2*v) }
func hash(x, y int) float64 {
	n := uint32(x)*0x7feb352d + uint32(y)*0x846ca68b
	n = (n ^ (n >> 16)) * 0x7feb352d
	n = (n ^ (n >> 15)) * 0x846ca68b
	return float64(n^(n>>16)) / 4294967296
}
func noise(x, y float64, n int) float64 {
	x *= float64(n)
	y *= float64(n)
	i, j := int(math.Floor(x)), int(math.Floor(y))
	u, v := smooth(fract(x)), smooth(fract(y))
	h := func(a, b int) float64 { return hash((a%n+n)%n, (b%n+n)%n) }
	return (h(i, j)*(1-u)+h(i+1, j)*u)*(1-v) + (h(i, j+1)*(1-u)+h(i+1, j+1)*u)*v
}

func Generate(kind Finish, n int) (Set, error) {
	if n < 32 || n > 2048 || n&(n-1) != 0 {
		return Set{}, fmt.Errorf("material size must be a power of two from 32 to 2048")
	}
	base, packed, norm := make([]byte, n*n*4), make([]byte, n*n*4), make([]byte, n*n*4)
	heights := make([]float64, n*n)
	for i := range n * n {
		x, y := i%n, i/n
		u, v := float64(x)/float64(n), float64(y)/float64(n)
		grain := hash(x, y) - .5
		coarse := noise(u, v, 7) - .5
		fine := noise(u, v, 39) - .5
		h, l, r, m := .65+.14*fine+.025*grain, .87+.14*coarse+.14*fine+.07*grain, .64+.14*fine, 0.
		switch kind {
		case Cobble, Clay, Slate:
			cols, rows := 8, 12
			if kind == Clay {
				cols, rows = 9, 18
			}
			if kind == Slate {
				cols, rows = 4, 4
			}
			a, b := u*float64(cols)+.045*fine, v*float64(rows)+.05*coarse
			row := int(math.Floor(b))
			a += float64(row&1) * .5
			stone := hash((int(math.Floor(a))+cols)%cols, (row+rows)%rows)
			ax, ay := math.Abs(fract(a)-.5), math.Abs(fract(b)-.5)
			rim := max(ax, ay) + max(0, min(ax, ay)-.38)*.28
			joint := smooth((.492 - rim) * 11)
			h = .08 + joint*(.63+.19*stone+.13*fine) + .03*grain
			l *= .39 + joint*(.42+.29*stone)
			r = .9 - joint*(.27+.22*stone) + .1*grain
		case Timber:
			wave := math.Sin(2 * math.Pi * (v*47 + coarse*.6 + noise(u, v, 4)*2))
			seam := smooth((.5 - math.Abs(fract(6*v)-.5)) * 26)
			l *= .57 + seam*(.35+.13*wave) + .13*coarse
			h = .14 + .57*seam + .024*wave + .014*grain
		case Plaster:
			h = .5 + .13*fine + .05*grain
			r = .85 + .1*grain
		case Brass:
			m = 1
			r = .24 + .15*hash(0, y) + .09*fine
			h = .5 + .012*hash(0, y)
		case Enamel:
			h = .51 + .008*grain
			r = .23 + .09*coarse
		case Linen:
			weave := math.Sin(2*math.Pi*48*u) * math.Sin(2*math.Pi*48*v)
			h = .52 + .087*weave
			l += .07 * weave
			r = .94
		default:
			return Set{}, fmt.Errorf("unknown finish %q", kind)
		}
		heights[i] = h
		for j := range 3 {
			base[4*i+j] = byteOf(l)
		}
		base[4*i+3] = 255
		packed[4*i], packed[4*i+1], packed[4*i+2], packed[4*i+3] = byteOf(h), byteOf(r), byteOf(m), 255
	}
	for i := range heights {
		x, y := i%n, i/n
		sample := func(x, y int) float32 { return float32(heights[(y+n)%n*n+(x+n)%n]) }
		d := mgl32.Vec3{sample(x-1, y) - sample(x+1, y), sample(x, y-1) - sample(x, y+1), float32(128) / float32(n)}.Normalize()
		for j := range 3 {
			norm[i*4+j] = byteOf(.5 + .5*float64(d[j]))
		}
		norm[i*4+3] = 255
	}
	return Set{squareTexture(string(kind)+".colour", n, base, true), squareTexture(string(kind)+".height-rough-metal", n, packed, false), squareTexture(string(kind)+".normal", n, norm, false)}, nil
}

// SquareTexture builds a complete mip chain for a square RGBA8 image.
// The returned texture keeps pix as its top level. Set srgb for colour maps.
func SquareTexture(label string, n int, pix []byte, srgb bool) (gfx.TextureData, error) {
	if n < 1 || n > 16384 || len(pix) != 4*n*n {
		return gfx.TextureData{}, fmt.Errorf("%s: invalid square RGBA8 image of size %d", label, n)
	}
	return squareTexture(label, n, pix, srgb), nil
}

func squareTexture(label string, n int, pix []byte, srgb bool) gfx.TextureData {
	t := gfx.TextureData{Label: label, Width: uint32(n), Height: uint32(n), Format: gfx.FormatRGBA8Unorm, Mips: [][]byte{pix}}
	if srgb {
		t.Format = gfx.FormatRGBA8UnormSRGB
	}
	for w := n; w > 1; w /= 2 {
		half := w / 2
		next := make([]byte, half*half*4)
		for j := range half {
			y0, y1 := j*w/half, (j+1)*w/half
			for i := range half {
				x0, x1 := i*w/half, (i+1)*w/half
				// Include the trailing row and column for odd-sized images.
				var sums [4]int
				for y := y0; y < y1; y++ {
					for x := x0; x < x1; x++ {
						for k := range 4 {
							a := int(pix[4*(y*w+x)+k])
							if srgb && k < 3 {
								a *= a
							}
							sums[k] += a
						}
					}
				}
				for k, sum := range sums {
					mean := float64(sum) / float64((x1-x0)*(y1-y0))
					if srgb && k < 3 {
						mean = math.Sqrt(mean)
					}
					next[4*(j*half+i)+k] = byte(mean + .5)
				}
			}
		}
		t.Mips = append(t.Mips, next)
		pix = next
	}
	return t
}

// Upload returns caller-owned textures. Destroy materials before releasing them.
func (s *Set) Upload(r gfx.Renderer) (gfx.MaterialTextures, error) {
	var t gfx.MaterialTextures
	dest := []*gfx.TextureID{&t.BaseColor, &t.MetallicRoughness, &t.Normal}
	for i, src := range []*gfx.TextureData{&s.Color, &s.Packed, &s.Normal} {
		id, err := r.UploadTexture(src)
		if err != nil {
			for _, x := range dest[:i] {
				_ = r.DestroyTexture(*x)
			}
			return gfx.MaterialTextures{}, err
		}
		*dest[i] = id
	}
	return t, nil
}
