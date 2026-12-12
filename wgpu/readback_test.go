package wgpu

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/trogonengine/core/contracts/gfx"
)

// readbackBackends are the backends the known-pattern test tries. One the
// machine lacks is skipped, with the reason.
var readbackBackends = []gfx.Backend{gfx.BackendSoftware, gfx.BackendVulkan, gfx.BackendGLES, gfx.BackendDX12, gfx.BackendMetal}

// The pattern is 13 by 9: an odd width, so a 52-byte row is padded to 256
// in the staging buffer, and a row misread by the padding shows.
const patW, patH = 13, 9

// patternPixel is the RGBA the known pattern has at (x, y), y counted down
// from the top row. The four channels differ from each other and every
// pixel differs from its neighbours, so a swapped channel, a flipped or
// shifted row all show.
func patternPixel(x, y int) [4]byte {
	return [4]byte{byte(10 + 17*x), byte(20 + 25*y), byte(250 - 3*x - 5*y), byte(128 + x + 3*y)}
}

// marked reports whether (x, y) is in the corner marker: the three pixels
// of the top-left corner, pure red. A Y-flip moves it to the bottom-left.
func marked(x, y int) bool { return x+y <= 1 }

var red = [4]byte{255, 0, 0, 255}

// TestReadPixelsKnownPattern checks gfx.ReadPixels, the one readback
// helper (blueprint §15.12, "Picking and readback"), on every backend
// this machine has: row padding (odd width), channel order (an RGBA and a
// BGRA texture, every channel distinct) and Y-flip (a red marker in the
// top-left corner). Each format is checked twice: a pattern uploaded with
// WriteTexture (the readback path alone), and the same pattern drawn by a
// shader from the fragment position with the marker drawn in NDC's
// top-left (the draw path too: NDC y up, framebuffer row 0 at the top).
func TestReadPixelsKnownPattern(t *testing.T) {
	for _, b := range readbackBackends {
		t.Run(string(b), func(t *testing.T) {
			d, err := Open(Config{Backend: b, NoFallback: true})
			if errors.Is(err, gfx.ErrNoAdapter) || errors.Is(err, gfx.ErrUnsupported) {
				t.Skipf("no %s adapter on this machine: %v", b, err)
			}
			if b == gfx.BackendGLES && err != nil && strings.Contains(err.Error(), "no GL context") {
				// The library opens a GL device only on a window's
				// context: windowless GLES is not available.
				t.Skipf("gles needs a window surface to open a device: %v", err)
			}
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := d.Close(); err != nil {
					t.Errorf("Close: %v", err)
				}
			}()
			t.Logf("%s on %s", b, d.Caps().Adapter)
			for _, f := range []gfx.TextureFormat{gfx.FormatRGBA8Unorm, gfx.FormatBGRA8Unorm} {
				t.Run(f.String()+"/upload", func(t *testing.T) { uploadPattern(t, d, f) })
				t.Run(f.String()+"/draw", func(t *testing.T) { drawPattern(t, d, f) })
			}
		})
	}
}

// uploadPattern writes the pattern, marker included, into a texture of
// format f in f's own channel order and reads it back.
func uploadPattern(t *testing.T, d *Device, f gfx.TextureFormat) {
	tex, err := d.CreateTexture(&gfx.TextureDesc{Label: "pattern", Width: patW, Height: patH, Format: f,
		Usage: gfx.TextureCopySrc | gfx.TextureCopyDst | gfx.TextureSampled})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Release(tex.Resource())
	data := make([]byte, patW*patH*4)
	for y := range patH {
		for x := range patW {
			px := patternPixel(x, y)
			if marked(x, y) {
				px = red
			}
			copy(data[(y*patW+x)*4:], px[:])
		}
	}
	if f == gfx.FormatBGRA8Unorm {
		gfx.SwizzleBGRA(data) // stored as B, G, R, A
	}
	if err := d.WriteTexture(tex, 0, 0, data); err != nil {
		t.Fatal(err)
	}
	checkPattern(t, d, tex, f, 0)
}

// drawPattern draws the pattern into a render target of format f: a
// full-screen triangle colours each pixel from its fragment position, then
// a small triangle in NDC's top-left corner draws the red marker.
func drawPattern(t *testing.T, d *Device, f gfx.TextureFormat) {
	tex, err := d.CreateTexture(&gfx.TextureDesc{Label: "pattern.rt", Width: patW, Height: patH, Format: f,
		Usage: gfx.TextureRenderTarget | gfx.TextureCopySrc})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Release(tex.Resource())
	// The marker triangle's legs are 2.5 pixels long: it covers the pixel
	// centres with x + y < 1.5, (0,0), (1,0) and (0,1), with a margin of
	// half a pixel to every other centre.
	mx, my := -1+2.5*2/float64(patW), 1-2.5*2/float64(patH)
	sh, err := d.CreateShader(&gfx.ShaderDesc{Label: "pattern", WGSL: fmt.Sprintf(`
struct VOut {
    @builtin(position) pos: vec4<f32>,
    @location(0) marker: f32,
}
@vertex fn vs(@builtin(vertex_index) i: u32) -> VOut {
    var p = array<vec2<f32>, 6>(vec2(-1.0, -1.0), vec2(3.0, -1.0), vec2(-1.0, 3.0),
        vec2(-1.0, 1.0), vec2(%f, 1.0), vec2(-1.0, %f));
    var o: VOut;
    o.pos = vec4<f32>(p[i], 0.0, 1.0);
    o.marker = select(0.0, 1.0, i >= 3u);
    return o;
}
@fragment fn fs(in: VOut) -> @location(0) vec4<f32> {
    if (in.marker > 0.5) {
        return vec4<f32>(1.0, 0.0, 0.0, 1.0);
    }
    let x = floor(in.pos.x);
    let y = floor(in.pos.y);
    return vec4<f32>(10.0 + 17.0 * x, 20.0 + 25.0 * y, 250.0 - 3.0 * x - 5.0 * y, 128.0 + x + 3.0 * y) / 255.0;
}
`, mx, my)})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Release(sh.Resource())
	pipe, err := d.CreatePipeline(&gfx.PipelineDesc{Label: "pattern", Shader: sh, VertexEntry: "vs", FragmentEntry: "fs",
		ColorFormat: f})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Release(pipe.Resource())
	l := &gfx.CommandList{}
	l.BeginPass(gfx.RenderPassDesc{Color: gfx.ColorAttachment{Target: tex, Clear: gfx.Color{A: 1}}})
	l.SetPipeline(pipe)
	l.Draw(6, 1, 0, 0)
	l.EndPass()
	idx, err := d.Submit(l)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Wait(idx); err != nil {
		t.Fatal(err)
	}
	checkPattern(t, d, tex, f, 1)
}

// checkPattern reads tex back with gfx.ReadPixels and compares it with the
// pattern, each channel within tol (a draw's float-to-unorm rounding).
func checkPattern(t *testing.T, d *Device, tex gfx.TextureID, f gfx.TextureFormat, tol int) {
	t.Helper()
	got := make([]byte, patW*patH*4)
	if err := gfx.ReadPixels(d, tex, f, got); err != nil {
		t.Fatal(err)
	}
	if px := [4]byte(got[0:4]); px != red {
		t.Errorf("top-left pixel %v, want the red marker %v (flipped or swizzled)", px, red)
	}
	if px := [4]byte(got[(patH-1)*patW*4:]); px == red {
		t.Error("the red marker is at the bottom-left: the image is upside down")
	}
	bad := 0
	for y := range patH {
		for x := range patW {
			want := patternPixel(x, y)
			if marked(x, y) {
				want = red
			}
			px := got[(y*patW+x)*4:]
			for c := range 4 {
				if d := int(px[c]) - int(want[c]); d > tol || d < -tol {
					if bad++; bad <= 5 {
						t.Errorf("pixel (%d, %d) = %v, want %v", x, y, px[:4], want)
					}
					break
				}
			}
		}
	}
	if bad > 5 {
		t.Errorf("%d pixels wrong in all", bad)
	}
}
