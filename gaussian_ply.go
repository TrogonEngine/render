package render

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/go-gl/mathgl/mgl32"
)

// DecodeGaussianPLY imports a 3D Gaussian Splatting point_cloud.ply with
// float32 vertex properties. ASCII and both binary byte orders are supported.
// Positions and rotations stay in source coordinates. Scale is logarithmic,
// opacity is a logit, and the RGB coefficients use degrees zero through three.
func DecodeGaussianPLY(data []byte) ([]Gaussian, error) {
	layout, body, err := gaussianHeader(data)
	if err != nil {
		return nil, err
	}
	n, nSH := layout.count, 1+len(layout.rest)/3
	stride := len(layout.columns) * 4
	// Validate the file footprint before allocating from an untrusted count.
	if layout.order != nil {
		if len(body)%stride != 0 || n != len(body)/stride {
			return nil, fmt.Errorf("render: Gaussian PLY vertex payload length mismatch")
		}
	} else if n > len(body)/max(1, 2*len(layout.columns)-1) {
		return nil, fmt.Errorf("render: truncated ASCII Gaussian PLY")
	}
	if n > math.MaxInt/nSH {
		return nil, fmt.Errorf("render: Gaussian PLY too large")
	}
	cloud := make([]Gaussian, n)
	coeff := make([]mgl32.Vec3, n*nSH)
	values := make([]float32, len(layout.columns))
	for i := range cloud {
		if layout.order != nil {
			for j := range values {
				values[j] = math.Float32frombits(layout.order.Uint32(body[j*4:]))
			}
			body = body[stride:]
		} else {
			line, tail, _ := bytes.Cut(body, []byte{'\n'})
			body = tail
			fields := bytes.Fields(line)
			if len(fields) != len(values) {
				return nil, fmt.Errorf("render: Gaussian PLY vertex %d has %d properties", i, len(fields))
			}
			for j, field := range fields {
				x, e := strconv.ParseFloat(string(field), 32)
				if e != nil {
					return nil, fmt.Errorf("render: invalid PLY vertex %d field %d", i, j)
				}
				values[j] = float32(x)
			}
		}
		g := &cloud[i]
		g.SH = coeff[i*nSH : (i+1)*nSH : (i+1)*nSH]
		if err := layout.vertex(values, g); err != nil {
			return nil, fmt.Errorf("render: Gaussian PLY vertex %d: %w", i, err)
		}
	}
	if len(bytes.TrimSpace(body)) > 0 {
		return nil, fmt.Errorf("render: trailing Gaussian PLY data")
	}
	return cloud, nil
}

type gaussianLayout struct {
	count   int
	order   binary.ByteOrder // nil for ASCII
	columns map[string]int
	rest    []int
}

func gaussianHeader(data []byte) (*gaussianLayout, []byte, error) {
	// The vertex-only format needs at most 62 standard properties.
	// Bound the header scan separately from the (often large) point data.
	const maxHeader = 65536
	h := &gaussianLayout{columns: make(map[string]int)}
	header := data[:min(len(data), maxHeader)]
	hasFormat, hasVertices := false, false
	rest := 0
	for row := 0; len(header) > 0; row++ {
		raw, tail, ok := bytes.Cut(header, []byte{'\n'})
		if !ok {
			break
		}
		header = tail
		fields := strings.Fields(string(raw))
		if row == 0 {
			if len(fields) != 1 || fields[0] != "ply" {
				return nil, nil, fmt.Errorf("render: missing PLY signature")
			}
			continue
		}
		if len(fields) == 0 {
			continue
		}
		switch fields[0] {
		case "comment", "obj_info":
		case "format":
			if hasFormat || len(fields) != 3 || fields[2] != "1.0" {
				return nil, nil, fmt.Errorf("render: invalid Gaussian PLY format")
			}
			hasFormat = true
			switch fields[1] {
			case "binary_little_endian":
				h.order = binary.LittleEndian
			case "binary_big_endian":
				h.order = binary.BigEndian
			case "ascii":
			default:
				return nil, nil, fmt.Errorf("render: unsupported PLY encoding")
			}
		case "element":
			if !hasFormat || hasVertices || len(fields) != 3 || fields[1] != "vertex" {
				return nil, nil, fmt.Errorf("render: expected a vertex-only Gaussian PLY")
			}
			n, err := strconv.Atoi(fields[2])
			if err != nil || n < 0 {
				return nil, nil, fmt.Errorf("render: invalid PLY vertex count")
			}
			h.count, hasVertices = n, true
		case "property":
			if !hasVertices || len(fields) != 3 || fields[1] != "float" && fields[1] != "float32" {
				return nil, nil, fmt.Errorf("render: expected float32 Gaussian PLY properties")
			}
			name := fields[2]
			if _, ok := h.columns[name]; ok {
				return nil, nil, fmt.Errorf("render: duplicate PLY property %q", name)
			}
			h.columns[name] = len(h.columns)
			if strings.HasPrefix(name, "f_rest_") {
				rest++
			}
		case "end_header":
			if !hasVertices || len(fields) != 1 {
				return nil, nil, fmt.Errorf("render: invalid Gaussian PLY header")
			}
			required := []string{"x", "y", "z", "scale_0", "scale_1", "scale_2", "rot_0", "rot_1", "rot_2", "rot_3", "opacity", "f_dc_0", "f_dc_1", "f_dc_2"}
			if rest%3 != 0 || !completeSH(1+rest/3) {
				return nil, nil, fmt.Errorf("render: incomplete or unsupported Gaussian SH degree")
			}
			for i := range rest {
				required = append(required, "f_rest_"+strconv.Itoa(i))
			}
			for _, name := range required {
				index, ok := h.columns[name]
				if !ok {
					return nil, nil, fmt.Errorf("render: missing Gaussian PLY property %q", name)
				}
				if strings.HasPrefix(name, "f_rest_") {
					h.rest = append(h.rest, index)
				}
			}
			return h, data[min(len(data), maxHeader)-len(header):], nil
		default:
			return nil, nil, fmt.Errorf("render: unexpected Gaussian PLY header line %d", row+1)
		}
	}
	return nil, nil, fmt.Errorf("render: missing or oversized Gaussian PLY header")
}

func (h *gaussianLayout) vertex(v []float32, g *Gaussian) error {
	for _, x := range v {
		if !finite(x) {
			return fmt.Errorf("non-finite property")
		}
	}
	get := func(name string) float32 { return v[h.columns[name]] }
	g.Position = mgl32.Vec3{get("x"), get("y"), get("z")}
	scale := func(name string) float32 { return float32(math.Exp(float64(get(name)))) }
	g.Scale = mgl32.Vec3{scale("scale_0"), scale("scale_1"), scale("scale_2")}
	g.Rotation = mgl32.Quat{W: get("rot_0"), V: mgl32.Vec3{get("rot_1"), get("rot_2"), get("rot_3")}}
	if g.Rotation.Len() == 0 {
		return fmt.Errorf("zero quaternion")
	}
	g.Color = mgl32.Vec4{1, 1, 1, float32(1 / (1 + math.Exp(-float64(get("opacity")))))}
	g.SH[0] = mgl32.Vec3{get("f_dc_0"), get("f_dc_1"), get("f_dc_2")}
	// The file stores all red terms first, followed by green and blue.
	for j, index := range h.rest {
		span := len(g.SH) - 1
		g.SH[1+j%span][j/span] = v[index]
	}
	if _, err := g.billboard(); err != nil {
		return err
	}
	g.Rotation = g.Rotation.Normalize()
	return nil
}
