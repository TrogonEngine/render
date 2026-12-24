package main

import (
	"bytes"
	"errors"
	"fmt"
	"math"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render"
)

var tableShots = []shot{
	look((*set).day, render.PostProcess{}),
	look((*set).day, render.PostProcess{Tables: gfx.TableMixes{{Table: gfx.ColorTableOf("teal"), Weight: 1}}}),
	look((*set).day, render.PostProcess{Tables: gfx.TableMixes{{Table: gfx.ColorTableOf("bleach"), Weight: 1}}}),
	look((*set).day, render.PostProcess{Tables: gfx.TableMixes{{Table: gfx.ColorTableOf("teal"), Weight: .5}, {Table: gfx.ColorTableOf("bleach"), Weight: .5}}}),
}

// addTables gives the renderer two looks. They are written as .cube files to
// go the way that a file from a grading program would.
func addTables(r *render.Renderer) error {
	mix := func(a, b, t float64) float64 { return a + (b-a)*t }
	smooth := func(a, b, x float64) float64 {
		t := min(max((x-a)/(b-a), 0), 1)
		return t * t * (3 - 2*t)
	}
	add := func(name string, look func(c [3]float64) [3]float64) error {
		const n = 33
		var b bytes.Buffer
		fmt.Fprintf(&b, "TITLE %q\nLUT_3D_SIZE %d\n", name, n)
		for i := range n * n * n {
			c := look([3]float64{float64(i%n) / (n - 1), float64(i/n%n) / (n - 1), float64(i/n/n) / (n - 1)})
			fmt.Fprintf(&b, "%.5f %.5f %.5f\n", min(max(c[0], 0), 1), min(max(c[1], 0), 1), min(max(c[2], 0), 1))
		}
		t, err := gfx.ParseCube(b.Bytes())
		if err != nil {
			return err
		}
		return r.SetColorTable(name, t)
	}
	luma := func(c [3]float64) float64 { return .2126*c[0] + .7152*c[1] + .0722*c[2] }
	return errors.Join(
		// Shadows go teal and skin tones orange, with greens held back.
		add("teal", func(c [3]float64) [3]float64 {
			y := luma(c)
			y2 := mix(y, y*y*(3-2*y), .55)
			warm := smooth(-.05, .3, c[0]-c[2])
			t := smooth(.1, .75, y2)
			shade := [3]float64{mix(-.05, .05, t), mix(.02, .005, t), mix(.06, -.07, t)}
			green := math.Max(0, c[1]-math.Max(c[0], c[2]))
			var out [3]float64
			for i := range out {
				out[i] = y2 + (c[i]-y)*mix(.75, 1.25, warm) + shade[i]
			}
			out[1] -= .45 * green
			return out
		}),
		// Bleach bypass: silver stays in the film.
		add("bleach", func(c [3]float64) [3]float64 {
			y := luma(c)
			var out [3]float64
			for i := range out {
				v := mix(c[i], y, .62)
				over := 1 - 2*(1-v)*(1-y)
				if y < .5 {
					over = 2 * v * y
				}
				out[i] = mix(v, over, .8)*.96 + .015
			}
			return out
		}))
}
