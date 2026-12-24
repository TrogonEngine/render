package render

import (
	"crypto/sha256"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/trogonengine/core/contracts/gfx"
)

// Only validated instructions and finite numeric literals enter the shader.
// Sharing a DAG emits a single temporary per node, even at high fan-out.
func surfaceWGSL(s *gfx.SurfaceGraph) (string, error) {
	if err := s.Validate(); err != nil {
		return "", err
	}
	src, _ := builtinFile("lit.wgsl")
	helpers, _ := builtinFile("surface_mapping.wgsl")
	num := func(f float32) string { return strconv.FormatFloat(float64(f), 'e', -1, 32) }
	var code strings.Builder
	leaves := map[string]string{
		"mask_g": "occ_tex.g", "mask_b": "occ_tex.b", "mask_a": "occ_tex.a",
		"u": "surface_uv0.x", "v": "surface_uv0.y", "world_x": "in.world.x", "world_y": "in.world.y", "world_z": "in.world.z",
		"surface_x": "geometric.x", "surface_y": "geometric.y", "surface_z": "geometric.z",
		"slope": "1.0-abs(geometric.y)", "facing": "abs(dot(n,normalize(frame.camera_pos.xyz-in.world)))",
		"height": "mr_tex.r", "roughness_map": "mr_tex.g", "metallic_map": "mr_tex.b", "ao": "occ_tex.r", "normal_x": "normal_texel.r", "normal_y": "normal_texel.g",
		"base_r": "base_tex.r", "base_g": "base_tex.g", "base_b": "base_tex.b", "vertex_r": "in.color.r", "vertex_g": "in.color.g", "vertex_b": "in.color.b",
		"track": "track.broken", "track_height": "track.height",
	}
	for i, node := range s.Nodes {
		var args [3]string
		for k, j := range node.Inputs {
			args[k] = fmt.Sprintf("px%d", j)
		}
		a, b, t := args[0], args[1], args[2]
		x := leaves[node.Op]
		switch node.Op {
		case "parameter":
			x = num(node.Value)
		case "invert":
			x = "1.0-" + a
		case "multiply":
			x = a + "*" + b
		case "square":
			x = a + "*" + a
		case "add":
			x = a + "+" + b
		case "subtract":
			x = a + "-" + b
		case "min", "max":
			x = node.Op + "(" + a + "," + b + ")"
		case "divide":
			x = "select(" + a + "/select(" + b + ",1.0," + b + "==0.0),0.0," + b + "==0.0)"
		case "power":
			x = "pow(max(" + a + ",1e-6)," + b + ")"
		case "step":
			x = "step(" + a + "," + b + ")"
		case "smoothstep":
			x = "smoothstep(0.0,1.0," + a + ")"
		case "fract", "abs", "sin":
			x = node.Op + "(" + a + ")"
		case "noise":
			x = "surface_noise(vec2<f32>(" + a + "," + b + "))"
		case "height_mix":
			x = "mix(" + a + "," + b + ",clamp(" + t + "+(" + b + "-" + a + ")*0.5,0.0,1.0))"
		case "mix":
			x = "mix(" + a + "," + b + "," + t + ")"
		}
		if x == "" {
			return "", fmt.Errorf("unsupported pixel node %q", node.Op)
		}
		fmt.Fprintf(&code, "let px%d: f32 = %s;\n", i+1, x)
	}
	dst := map[string]string{"red": "albedo.r", "green": "albedo.g", "blue": "albedo.b", "roughness": "raw", "metallic": "metallic", "weather_exposure": "weather_exposure", "wetness": "layers.finish.x", "anisotropy": "layers.finish.y", "sheen": "layers.finish.z", "clearcoat": "layers.finish.w", "glow.red": "emission.r", "glow.green": "emission.g", "glow.blue": "emission.b",
		"film": "surface_film.x", "film_thickness": "surface_film.z", "glints": "glints.amount"}
	for _, k := range slices.Sorted(maps.Keys(s.Outputs)) {
		lo, hi := "0.0", "1.0"
		if k == "anisotropy" {
			lo = "-1.0"
		}
		if k == "roughness" {
			lo = "0.045"
		}
		if strings.HasPrefix(k, "glow.") {
			hi = "65504.0"
		}
		if k == "film_thickness" {
			hi = "10000.0"
		}
		fmt.Fprintf(&code, "%s = clamp(px%d,%s,%s);\n", dst[k], s.Outputs[k], lo, hi)
	}
	// These edits target explicit extension points, shared with the ordinary PBR shader.
	scale := s.UVScale
	if scale == 0 {
		scale = 1
	}
	pre := "let surface_uv0 = in.uv * " + num(scale) + ";\n"
	if s.Parallax > 0 {
		pre += "let parallax_offset=surface_parallax(in,lit_uv(in,1u)*" + num(scale) + "," + num(s.Parallax) + ");\n"
	}
	if s.Triplanar {
		pre += "let axis_weights=surface_weights(in.normal);\n"
	}
	sample := func(tex string, slot int, freq float32) string {
		uv := fmt.Sprintf("lit_uv(in, %du)*%s", slot, num(scale))
		// A depth discontinuity between two adjacent parallax rays is not
		// a change in pixel footprint. Use the undisplaced UV derivatives
		// so recessed joints don't select a much blurrier mip than the stone.
		if s.Parallax > 0 && !s.Stochastic {
			base := fmt.Sprintf("(%s)*%s", uv, num(freq))
			return fmt.Sprintf("textureSampleGrad(%s,material_sampler,(%s+parallax_offset)*%s,dpdx(%s),dpdy(%s))", tex, uv, num(freq), base, base)
		}
		if s.Parallax > 0 {
			uv = "(" + uv + "+parallax_offset)"
		}
		if freq != 1 {
			uv = "(" + uv + ")*" + num(freq)
		}
		tap := func(pos string) string {
			if s.Stochastic {
				return "surface_random(" + tex + "," + pos + ")"
			}
			return "textureSample(" + tex + ",material_sampler," + pos + ")"
		}
		if !s.Triplanar {
			return tap(uv)
		}
		out := "("
		for i, axis := range []string{"zy", "xz", "xy"} {
			if i > 0 {
				out += "+"
			}
			sample := tap("in.world." + axis + "*" + num(scale*freq))
			if tex == "normal_tex" {
				sample = fmt.Sprintf("surface_normal_axis(%s,%du,in.normal,in.tangent)", sample, i)
			}
			out += sample + "*axis_weights." + string("xyz"[i])
		}
		return out + ")"
	}
	for i, tex := range []string{"base_color_tex", "metal_rough_tex", "normal_tex", "occlusion_tex", "emissive_tex"} {
		// Lightmap charts always use UV1 without material-space remapping.
		if s.DirectionalLightmap && i >= 3 {
			continue
		}
		x := sample(tex, i, 1)
		if i == 2 && s.Detail > 0 {
			x = "surface_detail(" + x + "," + sample(tex, i, 7) + "," + num(s.Detail) + ")"
		}
		src = strings.ReplaceAll(src, fmt.Sprintf("textureSample(%s, material_sampler, lit_uv(in, %du))", tex, i), x)
	}
	if s.DirectionalLightmap {
		src = strings.Replace(src, "// @surface_indirect", `
    let light_dir=occ_tex.rgb*2.0-1.0;
    let irradiance=emissive_tex_c.rgb*(emissive_tex_c.a*8.0);
    ambient=irradiance*max(0.0,1.0+dot(n-geometric,light_dir));
    inside=1.0;
    traced.a=0.0;`, 1)
		src = strings.ReplaceAll(src, "mix(1.0, occ_tex.r, material.params.w)", "1.0")
		src = strings.ReplaceAll(src, "material.emissive.rgb * emissive_tex_c.rgb", "material.emissive.rgb")
	}
	style := ""
	if s.ToonSteps > 1 {
		style = fmt.Sprintf("let y_toon=max(dot(color,vec3<f32>(0.2126,0.7152,0.0722)),0.001); color*=floor(y_toon*%d.0+0.5)/(%d.0*y_toon);\n", s.ToonSteps, s.ToonSteps)
	}
	if s.Outline > 0 {
		style += "color*=smoothstep(0.0," + num(s.Outline) + ",abs(dot(geometric,v)));\n"
	}
	src, more, late, err := surfaceEffects(s, src)
	if err != nil {
		return "", err
	}
	helpers += more.helpers
	pre += more.pre
	body := more.graph + code.String() + late
	return strings.NewReplacer("// @surface_helpers", helpers, "// @surface_uv", pre, "// @surface_graph", body, "// @surface_style", style).Replace(src), nil
}

func (r *Renderer) surfaceShader(s *gfx.SurfaceGraph) (string, error) {
	src, err := surfaceWGSL(s)
	if err != nil {
		return "", err
	}
	name := fmt.Sprintf("trogon.pbr.%x", sha256.Sum256([]byte(src)))
	fragment := strings.Replace(src, "#include \"lit_vertex.wgsl\"", "", 1)
	if !r.cache.has(name) {
		if err := r.RegisterMorphMaterial(name, fragment, litFeatures()...); err != nil {
			return "", err
		}
	}
	state := &r.decals.surface
	if state.graphs == nil {
		state.graphs = make(map[string]string)
	}
	state.graphs[name] = fragment
	if state.layout != 0 {
		if err := state.register(r, name, fragment); err != nil {
			return "", err
		}
	}
	return name, nil
}
