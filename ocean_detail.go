package render

import (
	"math"
	"math/rand/v2"
	"sync"

	"github.com/trogonengine/core/contracts/gfx"
)

// A single periodic tile packs wind-aligned slopes, foam cell edges and
// turbulence. Build it only when water is used, never in the frame loop.
var oceanDetail = sync.OnceValue(func() *gfx.TextureData {
	const size = 512
	t := &gfx.TextureData{Label: "ocean detail", Width: size, Height: size, Format: gfx.FormatRGBA8Unorm}
	pixels := make([]byte, 4*size*size)
	rng := rand.New(rand.NewPCG(42, 75))
	// Integer spatial frequencies make both the gradient and the height
	// continuous across tile boundaries. Reuse a cosine table for every row.
	var cosine [size]float32
	for i := range cosine {
		cosine[i] = float32(math.Cos(2 * math.Pi * float64(i) / size))
	}
	type band struct {
		kx, ky, phase int
		sx, sy        float32
	}
	var bands [80]band
	for i := range bands {
		w := 4 * math.Pow(24, rng.Float64())
		a := rng.NormFloat64() * .55
		kx, ky := math.Round(w*math.Cos(a)), math.Round(w*math.Sin(a))
		scale := 6.2 / math.Hypot(kx, ky)
		bands[i] = band{int(kx), int(ky), rng.IntN(size), float32(kx * scale), float32(ky * scale)}
	}
	const cells = 24
	var centers [cells][cells][2]float32
	for y := range centers {
		for x := range centers[y] {
			centers[y][x] = [2]float32{.1 + .8*rng.Float32(), .1 + .8*rng.Float32()}
		}
	}
	encode := func(x float32) byte { return byte(min(255, max(0, x+.5))) }
	for y := range size {
		var slope [size][2]float32
		for _, b := range bands {
			phase := b.phase + y*b.ky
			for x := range size {
				c := cosine[phase&(size-1)]
				slope[x][0] += b.sx * c
				slope[x][1] += b.sy * c
				phase += b.kx
			}
		}
		for x, s := range slope {
			u, v := float32(x)*cells/size, float32(y)*cells/size
			ix, iy := int(u), int(v)
			first, second := float32(10), float32(10)
			for j := iy - 1; j <= iy+1; j++ {
				for i := ix - 1; i <= ix+1; i++ {
					center := centers[(j+cells)%cells][(i+cells)%cells]
					dx, dy := u-float32(i)-center[0], v-float32(j)-center[1]
					d := dx*dx + dy*dy
					second = min(second, max(d, first))
					first = min(first, d)
				}
			}
			k := (y*size + x) * 4
			pixels[k], pixels[k+1] = encode(127.5+s[0]), encode(127.5+s[1])
			pixels[k+2] = encode(255 - 850*(second-first))
			pixels[k+3] = encode(first * 850)
		}
	}
	t.Mips = append(t.Mips, pixels)
	for width := size; width > 1; width /= 2 {
		next := make([]byte, width*width)
		for y := range width / 2 {
			for x := range width / 2 {
				for c := range 4 {
					i := (y*width+x)*8 + c
					j := i + 4*width
					next[(y*width/2+x)*4+c] = byte((int(pixels[i]) + int(pixels[i+4]) + int(pixels[j]) + int(pixels[j+4]) + 2) / 4)
				}
			}
		}
		t.Mips = append(t.Mips, next)
		pixels = next
	}
	return t
})
