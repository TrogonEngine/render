package render

import (
	"math"
	"runtime"
	"sync"
)

// The noise that shapes painted clouds: a block that tiles in all
// directions, as a stack of pictures with mip levels across. Red is smooth
// noise swollen into billows (Perlin-Worley noise), the others are cells of
// three sizes. It is made once, from fixed numbers.
const (
	cloudNoiseSize   = 128
	cloudNoiseLayers = 128
	cloudNoiseMips   = 6
)

func noiseHash(x, y, z, seed uint32) uint32 {
	h := x*0x8da6b343 ^ y*0xd8163841 ^ z*0xcb1ab31f ^ seed*0x9e3779b9
	h ^= h >> 15
	h *= 0x2c1b3c6d
	h ^= h >> 12
	h *= 0x297a2d39
	return h ^ h>>15
}

func noiseUnit(h uint32) float32 { return float32(h>>8) / (1 << 24) }

// noiseCells is a tile of random points, one in each of n cells a side.
type noiseCells struct {
	n      int
	points [][3]float32
}

func newNoiseCells(n int, seed uint32) noiseCells {
	c := noiseCells{n, make([][3]float32, n*n*n)}
	for i := range c.points {
		x, y, z := uint32(i%n), uint32(i/n%n), uint32(i/n/n)
		c.points[i] = [3]float32{noiseUnit(noiseHash(x, y, z, seed)), noiseUnit(noiseHash(x, y, z, seed+1)), noiseUnit(noiseHash(x, y, z, seed+2))}
	}
	return c
}

// at is 1 on a point and falls to 0 a cell away. The place is 0 to 1.
func (c *noiseCells) at(x, y, z float32) float32 {
	x, y, z = x*float32(c.n), y*float32(c.n), z*float32(c.n)
	ix, iy, iz := int(x), int(y), int(z)
	best := float32(1)
	for dz := -1; dz <= 1; dz++ {
		for dy := -1; dy <= 1; dy++ {
			row := (wrap(iz+dz, c.n)*c.n + wrap(iy+dy, c.n)) * c.n
			for dx := -1; dx <= 1; dx++ {
				p := &c.points[row+wrap(ix+dx, c.n)]
				a, b, d := float32(ix+dx)+p[0]-x, float32(iy+dy)+p[1]-y, float32(iz+dz)+p[2]-z
				best = min(best, a*a+b*b+d*d)
			}
		}
	}
	return 1 - float32(math.Sqrt(float64(best)))
}

func wrap(i, n int) int { return ((i % n) + n) % n }

// smoothNoise is gradient noise with a period of n cells, about -1 to 1.
func smoothNoise(x, y, z float32, n int, seed uint32) float32 {
	x, y, z = x*float32(n), y*float32(n), z*float32(n)
	ix, iy, iz := int(x), int(y), int(z)
	fx, fy, fz := x-float32(ix), y-float32(iy), z-float32(iz)
	corner := func(dx, dy, dz int) float32 {
		h := noiseHash(uint32(wrap(ix+dx, n)), uint32(wrap(iy+dy, n)), uint32(wrap(iz+dz, n)), seed)
		a, b, c := fx-float32(dx), fy-float32(dy), fz-float32(dz)
		// One of the twelve edges of a cube, after K. Perlin, 2002.
		u, v := a, b
		switch h & 3 {
		case 1:
			u, v = a, c
		case 2, 3:
			u, v = b, c
		}
		if h&4 != 0 {
			u = -u
		}
		if h&8 != 0 {
			v = -v
		}
		return u + v
	}
	ease := func(t float32) float32 { return t * t * t * (t*(t*6-15) + 10) }
	mix := func(a, b, t float32) float32 { return a + (b-a)*t }
	u, v, w := ease(fx), ease(fy), ease(fz)
	return mix(mix(mix(corner(0, 0, 0), corner(1, 0, 0), u), mix(corner(0, 1, 0), corner(1, 1, 0), u), v),
		mix(mix(corner(0, 0, 1), corner(1, 0, 1), u), mix(corner(0, 1, 1), corner(1, 1, 1), u), v), w)
}

// makeCloudNoise returns the texels of each mip level of each layer.
func makeCloudNoise() [cloudNoiseLayers][cloudNoiseMips][]byte {
	var out [cloudNoiseLayers][cloudNoiseMips][]byte
	var cells [5]noiseCells
	for i := range cells {
		cells[i] = newNoiseCells(4<<i, uint32(100*i+7))
	}
	unit := func(v float32) byte { return byte(min(max(v, 0), 1)*255 + .5) }
	var wg sync.WaitGroup
	// Leave a processor to the frame that goes on meanwhile.
	workers := max(1, runtime.GOMAXPROCS(0)-1)
	for w := range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for layer := w; layer < cloudNoiseLayers; layer += workers {
				img := make([]byte, 4*cloudNoiseSize*cloudNoiseSize)
				y := (float32(layer) + .5) / cloudNoiseLayers
				for j := range cloudNoiseSize {
					z := (float32(j) + .5) / cloudNoiseSize
					for i := range cloudNoiseSize {
						x := (float32(i) + .5) / cloudNoiseSize
						var c [5]float32
						for k := range c {
							c[k] = cells[k].at(x, y, z)
						}
						var soft, much float32 = 0, 1
						for o, n := 0, 4; o < 4; o, n = o+1, n*2 {
							soft += much * smoothNoise(x, y, z, n, uint32(o+50))
							much *= .5
						}
						soft = min(max(.5+.62*soft, 0), 1)
						heaps := c[0]*.625 + c[1]*.25 + c[2]*.125
						// Raise the smooth noise to at least the billows.
						at := img[4*(j*cloudNoiseSize+i):]
						at[0] = unit(heaps + soft*(1-heaps))
						at[1] = unit(c[1]*.625 + c[2]*.25 + c[3]*.125)
						at[2] = unit(c[2]*.625 + c[3]*.25 + c[4]*.125)
						at[3] = unit(c[3]*.7 + c[4]*.3)
					}
				}
				out[layer][0] = img
				for m := 1; m < cloudNoiseMips; m++ {
					n := cloudNoiseSize >> m
					last, next := out[layer][m-1], make([]byte, 4*n*n)
					for j := range n {
						for i := range n {
							for k := range 4 {
								a, b := 4*(2*j*2*n+2*i)+k, 4*((2*j+1)*2*n+2*i)+k
								next[4*(j*n+i)+k] = byte((int(last[a]) + int(last[a+4]) + int(last[b]) + int(last[b+4]) + 2) / 4)
							}
						}
					}
					out[layer][m] = next
				}
			}
		}()
	}
	wg.Wait()
	return out
}
