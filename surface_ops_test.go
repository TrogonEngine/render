package render

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// The shader compares each result with the expected number and lights up if
// all of them are right.
func TestSurfaceOperations(t *testing.T) {
	s := pictured(t)
	g := &gfx.SurfaceGraph{Outputs: map[string]int{}}
	node := func(op string, value float32, in ...int) int {
		g.Nodes = append(g.Nodes, gfx.PixelNode{Op: op, Value: value, Inputs: in})
		return len(g.Nodes)
	}
	num := func(v float32) int { return node("parameter", v) }
	good := num(1)
	expect := func(x int, want float32) {
		off := node("abs", 0, node("subtract", 0, x, num(want)))
		good = node("multiply", 0, good, node("step", 0, off, num(.001)))
	}
	zero := node("subtract", 0, node("u", 0), node("u", 0)) // known on the GPU only
	expect(node("divide", 0, num(3), num(4)), .75)
	expect(node("divide", 0, num(3), zero), 0)
	expect(node("power", 0, num(9), num(.5)), 3)
	expect(node("power", 0, num(-2), num(2)), 0)
	expect(node("step", 0, num(.5), num(.5)), 1)
	expect(node("step", 0, num(.5), num(.4)), 0)
	expect(node("surface_x", 0), 0)
	expect(node("surface_y", 0), 1)
	expect(node("surface_z", 0), 0)
	red := node("multiply", 0, good, num(4))
	g.Outputs["glow.red"] = red
	m, err := s.r.CreateMaterial(&gfx.MaterialDesc{Surface: g, Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{0, 0, 0, 1}, Roughness: 1}})
	if err != nil {
		t.Fatal(err)
	}
	s.add(0, 0, 0, 4, 4).Material = m
	if c := s.draw(t)(32, 32); c[0] < 150 || c[1] > 90 {
		t.Errorf("a result is wrong: the plate is %v, not red", c)
	}
}
