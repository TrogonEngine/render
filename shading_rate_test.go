package render

import (
	"image"
	"math"
	"testing"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
	"github.com/trogonengine/render/testscene"
)

// rateStage shows two walls side by side: the left one is plain, the right one
// has a picture of stripes two pixels wide from top to bottom.
func rateStage(t *testing.T, cfg Config) (s *stage, plain, stripes gfx.MaterialID) {
	t.Helper()
	s = volumeStage(t, cfg)
	if s.r.rates.dev == nil {
		t.Skip("the device has no shading rates")
	}
	s.w, s.h = 256, 128
	s.p.Views[0].Width, s.p.Views[0].Height = 256, 128
	s.p.Views[0].Proj = gfx.PerspectiveReverseZ(2*float32(math.Atan(.5)), 2, .1) // 128 pixels for 1 m at 1 m
	pixels := make([]byte, 128*128*4)
	for i := range 128 * 128 {
		v := byte(255 * (i >> 1 & 1))
		copy(pixels[i*4:], []byte{v, v, v, 255})
	}
	picture, err := s.r.UploadTexture(&gfx.TextureData{Label: "stripes", Width: 128, Height: 128, Format: gfx.FormatRGBA8Unorm, Mips: [][]byte{pixels}})
	if err != nil {
		t.Fatal(err)
	}
	return s, s.unlit(mgl32.Vec4{.5, .5, .5, 1}), s.rated(&gfx.MaterialDesc{Textures: gfx.MaterialTextures{BaseColor: picture}})
}

func (s *stage) rated(d *gfx.MaterialDesc) gfx.MaterialID {
	s.t.Helper()
	d.Label, d.Features, d.Params = "rated", []string{"UNLIT"}, gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, 1}, Roughness: 1, AlphaCutoff: .5}
	id, err := s.r.CreateMaterial(d)
	if err != nil {
		s.t.Fatal(err)
	}
	return id
}

// boardMesh is 2 by 2 m, faces +Z and shows a picture once.
func boardMesh() *gfx.MeshData {
	m := &gfx.MeshData{Label: "board", Format: gfx.MeshPosNormalUVTangent, Indices: []uint32{0, 1, 2, 0, 2, 3}}
	for _, uv := range []mgl32.Vec2{{0, 1}, {1, 1}, {1, 0}, {0, 0}} {
		m.Vertices = append(m.Vertices, 2*uv[0]-1, 1-2*uv[1], 0, 0, 0, 1, uv[0], uv[1], 1, 0, 0, 1)
	}
	return m
}

func board(mesh gfx.MeshID, m gfx.MaterialID, x float32) gfx.Instance {
	return gfx.Instance{Mesh: mesh, Material: m, Color: mgl32.Vec4{1, 1, 1, 1}, Transform: mgl32.Translate3D(x, 0, -1).Mul4(mgl32.Scale3D(.5, .5, 1))}
}

// rates returns the rates of the last frame, 16 by 8.
func (s *stage) rates() []byte {
	s.t.Helper()
	rates := make([]byte, 16*8)
	if err := s.r.dev.(gfx.Device).(interface {
		ReadTextureRegion(gfx.TextureID, uint32, uint32, []byte) error
	}).ReadTextureRegion(s.r.views[0].rates.texture, 16, 8, rates); err != nil {
		s.t.Fatal(err)
	}
	return rates
}

func TestVulkanAdaptiveShading(t *testing.T) {
	for _, aa := range []AntiAliasing{AAOff, AAMSAA4x, AATemporal} {
		t.Run(string(aa), func(t *testing.T) {
			var full *image.NRGBA
			for _, threshold := range []float32{0, .07} {
				s, plain, stripes := rateStage(t, Config{AdaptiveShading: threshold, AntiAliasing: aa})
				quad := s.mesh(boardMesh())
				s.p.Instances = []gfx.Instance{board(quad, plain, -.5), board(quad, stripes, .5)}
				img := s.draw()
				for range rateRefresh + 2 {
					s.p.Frame++
					s.p.Revision++
					img = s.draw()
				}
				if threshold == 0 {
					if full = img; s.r.views[0].rates.texture != 0 {
						t.Fatal("rates without the option")
					}
					continue
				}
				rates := s.rates()
				t.Logf("% d", rates[3*16:4*16])
				for i, rate := range rates {
					// The stripes run from top to bottom: only the height of
					// the block may grow there.
					x := i % 16
					if (x*3+i/16*5+int((s.r.stats.Frames-1)%rateRefresh))%rateRefresh == 0 {
						if rate != 0 {
							t.Fatalf("tile %d,%d has rate %d when it is shaded in full", x, i/16, rate)
						}
						continue
					}
					if x < 7 && rate != byte(gfx.ShadingRate4x4) || x > 8 && rate > byte(gfx.ShadingRate1x2) {
						t.Fatalf("tile %d,%d has rate %d", x, i/16, rate)
					}
				}
				if d := largestStep(full, img); d > 1 {
					t.Errorf("the picture is off by %d", d)
				}

				// The wall moves fast: its stripes blur.
				if aa != AAOff {
					continue
				}
				for i := range 4 {
					s.p.Frame++
					s.p.Views[0].View = mgl32.Translate3D(float32(i+1)*-12./128, 0, 0)
					s.draw()
				}
				if rate := s.rates()[4*16+11]; rate>>2 == 0 {
					t.Errorf("rate %d at 12 pixels a frame", rate)
				}
				// A tile gets its detail back within the refresh.
				for range rateRefresh {
					s.p.Frame++
					s.draw()
				}
				if rate := s.rates()[4*16+11]; rate>>2 != 0 {
					t.Errorf("rate %d once it stands", rate)
				}
				s.p.Frame++
				s.p.Views[0].Lens.Cut = true
				s.draw()
				for i, rate := range s.rates() {
					if rate != 0 {
						t.Fatalf("tile %d has rate %d after a cut", i, rate)
					}
				}
			}
		})
	}
}

func largestStep(a, b *image.NRGBA) (d int) {
	for i := range a.Pix {
		d = max(d, int(a.Pix[i])-int(b.Pix[i]), int(b.Pix[i])-int(a.Pix[i]))
	}
	return d
}

// A material has its own rate, with or without the rates of the tiles. What an
// alpha mask cuts out follows it, but not the tiles.
func TestVulkanMaterialShadingRate(t *testing.T) {
	s, plain, _ := rateStage(t, Config{})
	if _, err := s.r.CreateMaterial(&gfx.MaterialDesc{ShadingRate: 2}); err == nil {
		t.Error("accepted a rate that does not exist")
	}
	quad := s.mesh(boardMesh())
	pixels := make([]byte, 128*128*4)
	for i := range 128 * 128 {
		x, y := i%128, i/128
		alpha := byte(0)
		if dx, dy := x-64, y-64; dx*dx+dy*dy < 50*50 {
			alpha = 255
		}
		copy(pixels[i*4:], []byte{byte(2 * x), byte(2 * y), 0, alpha})
	}
	picture, err := s.r.UploadTexture(&gfx.TextureData{Label: "disc", Width: 128, Height: 128, Format: gfx.FormatRGBA8Unorm, Mips: [][]byte{pixels}})
	if err != nil {
		t.Fatal(err)
	}
	textures := gfx.MaterialTextures{BaseColor: picture}
	fine := s.rated(&gfx.MaterialDesc{Textures: textures})
	coarse := s.rated(&gfx.MaterialDesc{Textures: textures, ShadingRate: gfx.ShadingRate2x2})
	disc := s.rated(&gfx.MaterialDesc{Textures: textures, Alpha: gfx.AlphaMask})
	same := func(img *image.NRGBA, x0 int) (n int) {
		for y := 8; y < 120; y += 2 {
			for x := x0 + 8; x < x0+120; x += 2 {
				c := img.NRGBAAt(x, y)
				if c == img.NRGBAAt(x+1, y) && c == img.NRGBAAt(x, y+1) && c == img.NRGBAAt(x+1, y+1) {
					n++
				}
			}
		}
		return n
	}
	s.p.Instances = []gfx.Instance{board(quad, fine, -.5), board(quad, coarse, .5)}
	img := s.draw()
	if l, r := same(img, 0), same(img, 128); l > 600 || r != 56*56 {
		t.Errorf("%d blocks of one colour on the left and %d on the right, want few and %d", l, r, 56*56)
	}

	s.p.Instances = []gfx.Instance{board(quad, disc, -.5), board(quad, plain, .5)}
	s.p.Revision++
	before := s.draw()
	if err := s.r.SetAdaptiveShading(1); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		s.p.Frame++
		s.p.Revision++
		img = s.draw()
	}
	if rates := s.rates(); rates[4*16+4] != byte(gfx.ShadingRate4x4) {
		t.Fatal("rates", rates)
	}
	if d := largestStep(before, img); d > 1 {
		t.Errorf("the disc is off by %d", d)
	}
	if err := s.r.SetAdaptiveShading(2); err == nil {
		t.Error("accepted a threshold of 2")
	}
}

// While the pipelines for passes with rates are built, frames are drawn
// without them and lack nothing.
func TestVulkanAdaptiveShadingStart(t *testing.T) {
	s, plain, _ := rateStage(t, Config{})
	s.p.Instances = []gfx.Instance{board(s.mesh(boardMesh()), plain, 0)}
	before := s.draw()
	if err := s.r.SetAdaptiveShading(.1); err != nil {
		t.Fatal(err)
	}
	draws := s.r.stats.Draws
	for i := range 200 {
		s.p.Frame++
		s.p.Revision++
		if err := s.r.Render(s.p); err != nil {
			t.Fatal(err)
		}
		if d := largestStep(before, s.read()); d > 1 {
			t.Fatalf("frame %d is off by %d", i, d)
		}
		if !s.r.lastIncomp {
			break
		}
	}
	if s.r.stats.Draws == draws {
		t.Log("no draws counted")
	}
}

// rateDev is a null device with shading rates.
type rateDev struct{ *null.Device }

func (rateDev) ShadingRateTile() (w, h uint32) { return 16, 16 }

func rateRenderer(t *testing.T, cfg Config) (r *Renderer, cube gfx.MeshID) {
	t.Helper()
	cfg.Logger, cfg.NoBackgroundPrewarm = quietLogger(), true
	r, err := New(rateDev{null.New(null.Config{Features: gfx.FeatureVariableRateShading | gfx.FeatureBindlessTextures})}, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeAll(t, r, r.dev.(rateDev).Device) })
	m, err := testscene.Upload(r)
	if err != nil {
		t.Fatal(err)
	}
	return r, m.Cube
}

func rateFrame(t *testing.T, r *Renderer, p *gfx.FramePacket) {
	t.Helper()
	p.Frame++
	p.Revision++
	p.Views = []gfx.View{{View: mgl32.Ident4(), Proj: mgl32.Perspective(1, 1, .1, 100), Width: 64, Height: 64}}
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
}

// A mirrored object draws with pipelines of its own. While those for a pass
// with rates are built, the pass has to go without rates for it too.
func TestAdaptiveShadingStartMirrored(t *testing.T) {
	r, cube := rateRenderer(t, Config{})
	p := &gfx.FramePacket{Instances: []gfx.Instance{{Mesh: cube, Transform: mgl32.Translate3D(0, 0, -5).Mul4(mgl32.Scale3D(-1, 1, 1)), Color: mgl32.Vec4{1, 1, 1, 1}}}}
	for range 3 {
		rateFrame(t, r, p)
		waitSettled(t, r.Pipelines())
	}
	frame := func() uint64 {
		before := r.stats
		rateFrame(t, r, p)
		if r.stats.SkippedDraws != before.SkippedDraws {
			t.Error("a draw was skipped")
		}
		return uint64(r.stats.Draws - before.Draws)
	}
	draws := frame()
	if err := r.SetAdaptiveShading(.01); err != nil {
		t.Fatal(err)
	}
	waitSettled(t, r.Pipelines())
	for i := range 3 {
		if n := frame(); n < draws {
			t.Errorf("frame %d has %d draws, and had %d without rates", i, n, draws)
		}
		waitSettled(t, r.Pipelines())
	}
	if r.rates.missing {
		t.Error("the pipelines with rates never came")
	}
}

// One command of the material table can draw an object that fades, whose edges
// need the full rate, behind one that does not.
func TestAdaptiveShadingJoinedFade(t *testing.T) {
	for _, fading := range []int{-1, 0, 1} {
		r, cube := rateRenderer(t, Config{MaterialTextures: 64, AdaptiveShading: .01})
		p := &gfx.FramePacket{}
		for i := range 2 {
			in := gfx.Instance{Mesh: cube, Material: tableMaterial(t, r, tableTile(t, r, i)), Transform: mgl32.Translate3D(float32(i)-.5, 0, -5), Color: mgl32.Vec4{1, 1, 1, 1}}
			if i == fading {
				in.Fade = .5
			}
			p.Instances = append(p.Instances, in)
		}
		for range tableLateFrames {
			rateFrame(t, r, p)
			waitSettled(t, r.Pipelines())
		}
		if s := r.MaterialTable(); s.Joined != 1 {
			t.Fatalf("fading %d: the table joined %d batches, want 1", fading, s.Joined)
		}
		rated, rate, draws := false, gfx.ShadingRate(0), 0
		for _, c := range r.cmds.Cmds {
			switch c.Op {
			case gfx.OpBeginPass:
				rated = r.cmds.Passes[c.Index].ShadingRate != 0
			case gfx.OpSetShadingRate:
				rate = gfx.ShadingRate(c.Index)
			case gfx.OpDrawIndexed:
				if !rated {
					continue
				}
				draws++
				if fixed := rate&gfx.ShadingRateFixed != 0; fixed != (fading >= 0) {
					t.Errorf("fading %d: drawn with rate %d", fading, rate)
				}
			}
		}
		if draws != 1 {
			t.Errorf("fading %d: %d draws with rates, want 1", fading, draws)
		}
	}
}
