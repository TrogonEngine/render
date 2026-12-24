package main

import (
	"bytes"
	"fmt"
	"image"
	"image/jpeg"
	"math"
	"testing/fstest"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/video"
)

// filmLight is the side of the picture that the screen's light sends out.
const filmLight = 64

// film makes a short film of a sunset as numbered images, and a screen to
// play it on. A game would open a file: video.Open reads AVI and GIF.
func (s *set) film() error {
	files := fstest.MapFS{}
	for i := range 12 {
		var b bytes.Buffer
		if err := jpeg.Encode(&b, sunset(float64(i)/12), &jpeg.Options{Quality: 92}); err != nil {
			return err
		}
		files[fmt.Sprintf("sunset%d.jpg", i)] = &fstest.MapFile{Data: b.Bytes()}
	}
	d, err := video.OpenImages(files, "sunset*.jpg", 12)
	if err != nil {
		return err
	}
	if s.reel, err = video.NewPlayer(d, video.Options{Loop: true}); err != nil {
		return err
	}
	if s.show, err = video.NewScreen(s.r, "film", s.reel); err != nil {
		return err
	}
	if err := s.show.Light(1); err != nil {
		return err
	}
	m := gfx.MaterialDesc{Label: "film", NoCastShadows: true,
		Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{.01, .01, .01, 1}, Roughness: .5, Emissive: vec{1.4, 1.4, 1.4}}}
	m.Textures.Emissive = s.show.Texture
	id, err := s.r.CreateMaterial(&m)
	s.screen = append(s.screen, id)
	return err
}

// sunset is a frame of the film: the sun over the sea, and a sail.
func sunset(t float64) image.Image {
	const w, h = 1280, 720
	im := image.NewRGBA(image.Rect(0, 0, w, h))
	mix := func(a, b [3]float64, k float64) (c [3]float64) {
		k = min(max(k, 0), 1)
		for i := range c {
			c[i] = a[i] + (b[i]-a[i])*k
		}
		return c
	}
	sky := func(x, y float64) [3]float64 { // y up from the horizon, in heights
		c := mix([3]float64{255, 128, 48}, [3]float64{196, 58, 92}, y*2.4)
		c = mix(c, [3]float64{42, 38, 104}, y*1.7-.25)
		d := math.Hypot(x-.25, y-.13)
		c = mix(c, [3]float64{255, 214, 120}, math.Exp(-d*7)*.9)
		return mix(c, [3]float64{255, 246, 214}, (.075-d)*200)
	}
	for y := range h {
		for x := range w {
			u, v := (float64(x)-w/2)/h, .56-float64(y)/h
			var c [3]float64
			if v >= 0 {
				c = sky(u, v)
			} else {
				// Waves tilt the mirror image more near the eye.
				z := .06 / (-v + .004)
				swell := math.Sin(z*46+t*2*math.Pi) + math.Sin(z*83+u*z*14-t*4*math.Pi) + .7*math.Sin(u*z*37+z*21+t*2*math.Pi)
				c = mix(sky(u+swell*.006*-v*9, -v*.8+math.Abs(swell)*.05), [3]float64{16, 34, 72}, .32+.10*swell-v*.35)
			}
			// The hull and two sails.
			bx, by := u+.32-.05*t, v+.02-.004*math.Sin(t*2*math.Pi)
			if by > 0 && by < .02 && math.Abs(bx) < .07+by*.8 || by > .03 && by < .30 && (bx > .004 && bx < (.30-by)*.40 || bx < -.004 && bx > -(.26-by)*.28) {
				c = [3]float64{38, 20, 34}
			}
			p := im.Pix[im.PixOffset(x, y):]
			p[0], p[1], p[2], p[3] = uint8(min(c[0], 255)), uint8(min(c[1], 255)), uint8(min(c[2], 255)), 255
		}
	}
	return im
}

// cinema is a dark room with a large screen that lights it.
func cinema(s *set, p *gfx.FramePacket, on bool) {
	s.eye, s.at, s.fov = vec{-2.9, 1.7, 4.6}, vec{.2, 1.35, -3}, .82
	s.hall(p)
	p.Sun = gfx.DirectionalLight{Direction: vec{0, -1, 0}, Ambient: .4}
	p.Environment.Sky = gfx.Sky{Zenith: vec{.01, .012, .016}, Horizon: vec{.02, .02, .022}, Ground: vec{.01, .01, .01}}
	p.Lights = p.Lights[:0]
	p.Instances = p.Instances[:len(p.Instances)-2] // the hall's lamps
	s.ball(p, s.gloss, vec{.8, .8, .8}, vec{2.3, 0, -1.2})
	s.ball(p, s.metal, vec{.95, .93, .88}, vec{-1.1, 0, -.6})
	const w, h = 6.4, 3.6
	at := vec{0, 2.05, -5.42}
	add(p, s.m.Cube, s.satin, vec{.02, .02, .022}, at.Add(vec{0, 0, -.05}), vec{w/2 + .08, h/2 + .08, .05})
	if !on {
		s.pictureAt(p, s.lamp(vec{.004, .005, .008}), at, w, h)
		return
	}
	// The packet is drawn many times: move the film once.
	if err := s.show.Update(250 * time.Millisecond); err != nil {
		panic(err)
	}
	s.reel.Wait()
	if err := s.show.Update(0); err != nil {
		panic(err)
	}
	s.pictureAt(p, s.screen[0], at, w, h)
	p.Lights = append(p.Lights, gfx.Light{Type: gfx.LightRect, Position: at.Add(vec{0, 0, .03}), Direction: vec{0, 0, 1}, Up: vec{0, 1, 0},
		Width: w, Height: h, Color: vec{1, 1, 1}, Intensity: 16, Range: 14, Image: 1, Shadows: true})
}

func (s *set) pictureAt(p *gfx.FramePacket, mat gfx.MaterialID, at vec, w, h float32) {
	p.Instances = append(p.Instances, gfx.Instance{Mesh: s.pane, Material: mat, Color: mgl32.Vec4{1, 1, 1, 1},
		Transform: mgl32.Translate3D(at[0], at[1], at[2]+.01).Mul4(mgl32.Scale3D(w, h, 1))})
}
