package surfaces

import (
	"fmt"
	"image"
	"image/draw"
	_ "image/jpeg"
	_ "image/png"
	"io/fs"
	"math"
	"path"
)

// Maps describes a square material set relative to an asset filesystem.
// Scalar maps use red. Missing metalness means dielectric. DirectX normals
// are converted to tangent-space +Y on import.
type Maps struct {
	Color, Normal, Roughness, Height, Metallic string
	DirectX                                    bool
}

// ScanMaps describes a standard four-map Poly Haven download.
func ScanMaps(folder, name, size string) Maps {
	file := func(channel string) string { return path.Join(folder, name+"_"+channel+"_"+size+".jpg") }
	return Maps{Color: file("diff"), Normal: file("nor_gl"), Roughness: file("rough"), Height: file("disp")}
}

func readPixels(src fs.FS, name string, want int) (int, []byte, error) {
	if !fs.ValidPath(name) {
		return 0, nil, fmt.Errorf("invalid material path %q", name)
	}
	f, err := src.Open(name)
	if err != nil {
		return 0, nil, err
	}
	cfg, _, err := image.DecodeConfig(f)
	f.Close()
	if err != nil {
		return 0, nil, fmt.Errorf("%s: %w", name, err)
	}
	n := cfg.Width
	if n < 1 || n > 8192 || cfg.Height != n || want != 0 && want != n {
		return 0, nil, fmt.Errorf("%s: unexpected %dx%d material map (expected square, side %d)", name, n, cfg.Height, want)
	}
	f, err = src.Open(name)
	if err != nil {
		return 0, nil, err
	}
	defer f.Close()
	im, _, err := image.Decode(f)
	if err != nil {
		return 0, nil, fmt.Errorf("%s: %w", name, err)
	}
	if im.Bounds().Dx() != n || im.Bounds().Dy() != n {
		return 0, nil, fmt.Errorf("%s: material changed while decoding", name)
	}
	pix := image.NewNRGBA(image.Rect(0, 0, n, n))
	draw.Draw(pix, pix.Bounds(), im, im.Bounds().Min, draw.Src)
	return n, pix.Pix, nil
}

// Import builds all three mip chains without modifying the source files.
// The packed texture uses R for relief, G for roughness and B for metal.
func Import(src fs.FS, label string, m Maps) (Set, error) {
	n, base, err := readPixels(src, m.Color, 0)
	if err != nil {
		return Set{}, err
	}
	_, normal, err := readPixels(src, m.Normal, n)
	if err != nil {
		return Set{}, err
	}
	packed := make([]byte, n*n*4)
	for i := 0; i < len(packed); i += 4 {
		if m.DirectX {
			normal[i+1] = 255 - normal[i+1]
		}
		normal[i+3], packed[i+3] = 255, 255
	}
	for c, file := range []string{m.Height, m.Roughness, m.Metallic} {
		if file == "" && c == 2 {
			continue
		}
		_, pix, err := readPixels(src, file, n)
		if err != nil {
			return Set{}, err
		}
		for i := 0; i < len(packed); i += 4 {
			packed[i+c] = pix[i]
		}
	}
	s := Set{Color: squareTexture(label+".colour", n, base, true), Normal: squareTexture(label+".normal", n, normal, false), Packed: squareTexture(label+".height-rough-metal", n, packed, false)}
	s.foldSlopes()
	return s, nil
}

// foldSlopes moves the detail that the smaller normal maps lose into roughness,
// so that a bumpy surface does not turn glossy in the distance.
func (s Set) foldSlopes() {
	// The length of the average tangent-space normal encodes unresolved
	// slopes. Fold the variance into GGX roughness before renormalizing.
	for level := 1; level < len(s.Normal.Mips); level++ {
		normals, mr := s.Normal.Mips[level], s.Packed.Mips[level]
		for i := 0; i < len(normals); i += 4 {
			x, y, z := float64(normals[i])/127.5-1, float64(normals[i+1])/127.5-1, float64(normals[i+2])/127.5-1
			l := math.Sqrt(x*x + y*y + z*z)
			alpha := float64(mr[i+1]) / 255
			alpha *= alpha
			mr[i+1] = byteOf(math.Sqrt(math.Sqrt(alpha*alpha + min(.18, max(0, 1-l)))))
			if l < .01 {
				normals[i], normals[i+1], normals[i+2] = 128, 128, 255
				continue
			}
			normals[i], normals[i+1], normals[i+2] = byteOf(.5+.5*x/l), byteOf(.5+.5*y/l), byteOf(.5+.5*z/l)
		}
	}
}
