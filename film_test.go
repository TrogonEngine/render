package render

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"testing"
	"testing/fstest"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/video"
)

// A film moves with the game's clock on a surface, and in the light that
// the surface gives.
func TestFilmOnScreen(t *testing.T) {
	files := fstest.MapFS{}
	for i, c := range []color.RGBA{{255, 0, 0, 255}, {0, 255, 0, 255}, {0, 0, 255, 255}} {
		im := image.NewRGBA(image.Rect(0, 0, 64, 48))
		draw.Draw(im, im.Rect, image.NewUniform(c), image.Point{}, draw.Src)
		var b bytes.Buffer
		if err := jpeg.Encode(&b, im, nil); err != nil {
			t.Fatal(err)
		}
		files[string(rune('a'+i))+".jpg"] = &fstest.MapFile{Data: b.Bytes()}
	}
	film, err := video.OpenImages(files, "*.jpg", 10)
	if err != nil {
		t.Fatal(err)
	}
	p, err := video.NewPlayer(film, video.Options{Loop: true})
	if err != nil {
		t.Fatal(err)
	}
	s := pictured(t, &LightImage{Size: 16, Frames: [][]float32{make([]float32, 16*16*3)}})
	screen, err := video.NewScreen(s.r, "film", p)
	if err != nil {
		t.Fatal(err)
	}
	defer screen.Close()
	if err := screen.Light(1); err != nil {
		t.Fatal(err)
	}
	d := gfx.MaterialDesc{Label: "film", Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{0, 0, 0, 1}, Roughness: 1, Emissive: mgl32.Vec3{1, 1, 1}}}
	d.Textures.Emissive = screen.Texture
	mat, err := s.r.CreateMaterial(&d)
	if err != nil {
		t.Fatal(err)
	}
	// The film on the left, and a wall it lights on the right.
	s.add(-2, 0, 0, 4, 8).Material = mat
	s.add(2, 0, 0, 4, 8)
	s.p.Lights = []gfx.Light{{Type: gfx.LightSpot, Position: mgl32.Vec3{2, 3, 0}, Direction: mgl32.Vec3{0, -1, 0}, Color: mgl32.Vec3{1, 1, 1}, Intensity: 30, Range: 10, Inner: .6, Outer: .7, Image: 1}}
	step := time.Duration(0)
	for i, is := range []func([3]byte) bool{red, green, func(c [3]byte) bool { return int(c[2]) > int(c[0])+60 && int(c[2]) > int(c[1])+60 }, red} {
		if err := screen.Update(step); err != nil {
			t.Fatal(err)
		}
		p.Wait()
		if err := screen.Update(0); err != nil {
			t.Fatal(err)
		}
		at := s.draw(t)
		if a, b := at(18, 32), at(46, 32); !is(a) || !is(b) {
			t.Errorf("after %d frames the screen is %v and the wall %v", i, a, b)
		}
		step = 100 * time.Millisecond
	}
}
