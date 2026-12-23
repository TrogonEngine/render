package render

import (
	"encoding/binary"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// FilmCamera uses millimetres for the film gate and lens, seconds for
// exposure and metres for focus. Gate fit crops the longer axis.
type FilmCamera struct {
	Iris                                                gfx.Iris
	Width, Height, Focal, Aperture, Shutter, ISO, Focus float32
	Auto                                                bool
	Meter                                               float32 // 0 average, 1 centre weighted
	Distortion, Glare                                   float32
	LUT                                                 [17]mgl32.Vec3 // channel curves sampled from 0 to 1
	UseLUT                                              bool
}

func StandardCamera() FilmCamera {
	f := FilmCamera{Width: 36, Height: 24, Focal: 50, Aperture: 2.8, Shutter: 1.0 / 48, ISO: 100, Focus: 3}
	for i := range f.LUT {
		v := float32(i) / 16
		f.LUT[i] = mgl32.Vec3{v, v, v}
	}
	return f
}
func validIris(i gfx.Iris) bool {
	return (i.Blades == 0 || i.Blades >= 3 && i.Blades <= 16) && finite(i.Rotation, i.Roundness, i.Squeeze, i.CatEye) &&
		i.Roundness >= 0 && i.Roundness <= 1 && (i.Squeeze == 0 || i.Squeeze >= .25 && i.Squeeze <= 4) && i.CatEye >= 0 && i.CatEye <= 1
}

func (f FilmCamera) Validate() error {
	if !validIris(f.Iris) {
		return fmt.Errorf("render: invalid aperture shape")
	}
	if !finite(f.Width, f.Height, f.Focal, f.Aperture, f.Shutter, f.ISO, f.Focus, f.Meter, f.Distortion, f.Glare) || min(f.Width, f.Height, f.Focal, f.Aperture, f.Shutter, f.ISO, f.Focus) <= 0 || max(f.Width, f.Height) > 200 || f.Focal > 2000 || f.Shutter > 10 || f.ISO > 1e7 || f.Meter < 0 || f.Meter > 1 || mgl32.Abs(f.Distortion) > .5 || f.Glare < 0 || f.Glare > 2 {
		return fmt.Errorf("render: invalid camera parameters")
	}
	for _, rgb := range f.LUT {
		for _, x := range rgb {
			if !(x >= 0 && x <= 1) {
				return fmt.Errorf("render: curve outside display range")
			}
		}
	}
	return nil
}
func (f FilmCamera) Apply(v *gfx.View, fps float32, track *mgl32.Vec3) error {
	if err := f.Validate(); err != nil {
		return err
	}
	if !(fps > 0 && fps <= 10000) || v.Width == 0 || v.Height == 0 {
		return fmt.Errorf("render: invalid film rate or gate")
	}
	aspect := float32(v.Width) / float32(v.Height)
	height := min(f.Height, f.Width/aspect)
	focus := f.Focus
	if track != nil {
		focus = -v.View.Mul4x1(track.Vec4(1))[2]
		if !(focus > 0 && finite(focus)) {
			return fmt.Errorf("render: focus target behind camera")
		}
	}
	v.Proj = gfx.PerspectiveReverseZ(2*float32(math.Atan(float64(height/(2*f.Focal)))), aspect, .01)
	v.Optics.Iris = f.Iris
	l := &v.Lens
	l.FStop, l.FocusDistance, v.Optics.SensorHeight = f.Aperture, focus, height*.001
	l.MotionBlur = min(1, f.Shutter*fps)
	l.AutoExposure, v.Optics.Meter = f.Auto, f.Meter
	// Relative to an f/2.8, 1/48, ISO 100 scene.
	v.Optics.Gain = min(65536, max(.00001, f.ISO*.01*f.Shutter*48*7.84/(f.Aperture*f.Aperture)))
	v.Optics.Glare, v.Optics.Distortion, v.Optics.Curve, v.Optics.UseCurve = f.Glare, f.Distortion, f.LUT, f.UseLUT
	return nil
}

// Display describes scRGB and HDR10 levels in nits. HDR outputs use
// these levels. An 8-bit view in the same packet keeps SDR tonemapping.
type Display struct{ PaperWhite, Peak, UI float32 }

func (d Display) validate() error {
	if !(d.PaperWhite >= 40 && d.PaperWhite <= d.Peak && d.Peak <= 10000 && d.UI >= 1 && d.UI <= d.Peak) {
		return fmt.Errorf("render: invalid display luminance")
	}
	return nil
}
func halfValue(raw []byte) float32 {
	v := binary.LittleEndian.Uint16(raw)
	m := uint32(v & 1023)
	e := uint32(v >> 10 & 31)
	sign := uint32(v>>15) << 31
	if e == 0 {
		if sign != 0 {
			return -float32(m) / 16777216
		}
		return float32(m) / 16777216
	}
	if e == 31 {
		e = 143
	}
	return math.Float32frombits(sign | (e+112)<<23 | m<<13)
}

// decodeHDR10 converts absolute PQ values back to linear Rec.709 at 80 nits/unit.
func decodeHDR10(word uint32) mgl32.Vec4 {
	decode := func(v uint32) float32 {
		p := math.Pow(float64(v&1023)/1023, 1/78.84375)
		return float32(125 * math.Pow(max(0, p-.8359375)/(18.8515625-18.6875*p), 1/.1593017578125))
	}
	r, g, b := decode(word), decode(word>>10), decode(word>>20)
	return mgl32.Vec4{1.660491*r - .587641*g - .072850*b, -.124550*r + 1.132900*g - .008350*b, -.018151*r - .100579*g + 1.118730*b, float32(word>>30) / 3}
}

// ReadLinearView reads an offscreen scRGB or packed HDR10 view as linear scRGB.
func (r *Renderer) ReadLinearView(view int) ([]mgl32.Vec4, error) {
	if view < 0 || view >= len(r.views) {
		return nil, gfx.ErrInvalidHandle
	}
	t := &r.views[view]
	if (t.outFormat != hdrFormat && t.outFormat != gfx.FormatRGB10A2Unorm) || t.surface || t.out == 0 {
		return nil, gfx.ErrUnsupported
	}
	pixels := make([]mgl32.Vec4, int(t.nativeW)*int(t.nativeH))
	raw := make([]byte, len(pixels)*t.outFormat.BytesPerPixel())
	if err := r.dev.ReadTextureRegion(t.out, t.nativeW, t.nativeH, raw); err != nil {
		return nil, err
	}
	for i := range pixels {
		if t.outFormat == gfx.FormatRGB10A2Unorm {
			pixels[i] = decodeHDR10(binary.LittleEndian.Uint32(raw[i*4:]))
			continue
		}
		for j := range pixels[i] {
			pixels[i][j] = halfValue(raw[i*8+2*j:])
		}
	}
	return pixels, nil
}
func (r *Renderer) readSDR(view int, dst []byte) error {
	img, err := r.ReadLinearView(view)
	if err != nil {
		return err
	}
	if len(dst) != len(img)*4 {
		return fmt.Errorf("render: invalid SDR capture length")
	}
	for i, p := range img {
		for j := range 3 {
			v := float64(min(1, max(0, p[j]*80/r.cfg.Display.PaperWhite)))
			if v <= .0031308 {
				v *= 12.92
			} else {
				v = 1.055*math.Pow(v, 1/2.4) - .055
			}
			dst[i*4+j] = byte(v*255 + .5)
		}
		dst[i*4+3] = 255
	}
	return nil
}

// CameraFile is an editable Studio camera and world-space volume stack.
type CameraFile struct {
	Camera  FilmCamera
	Base    PostProcess
	Volumes []PostProcessVolume
}

func (c CameraFile) Validate() error {
	if err := c.Camera.Validate(); err != nil {
		return err
	}
	return validateLooks(c.Base, c.Volumes)
}
func (c CameraFile) Save() ([]byte, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}
	return json.Marshal(c, jsontext.WithIndent("  "))
}
func LoadCamera(data []byte) (CameraFile, error) {
	var c CameraFile
	if err := json.Unmarshal(data, &c, json.RejectUnknownMembers(true)); err != nil {
		return c, err
	}
	return c, c.Validate()
}
