package render

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// effectCode is what the effects of a surface graph add to its shader: code
// before the texture samples, where derivatives are allowed, and code
// before the nodes of the graph.
type effectCode struct{ helpers, pre, graph string }

func wgslFloat(f float32) string {
	x := strconv.FormatFloat(float64(f), 'f', -1, 32)
	if !strings.Contains(x, ".") {
		x += ".0"
	}
	return x
}

// surfaceEffects adds the thin film, the glints and the interior of a
// surface graph. Shaders of other graphs, and the common one, do not hold a
// line of them. late runs after the nodes.
func surfaceEffects(s *gfx.SurfaceGraph, src string) (_ string, add effectCode, late string, err error) {
	if s.Outputs["film"]+s.Outputs["film_thickness"] > 0 {
		// The output varies a film that the material may leave out.
		src = strings.ReplaceAll(src, "material.film", "surface_film")
		add.graph += "var surface_film = material.film;\nif (surface_film.y < 1.0) { surface_film.y = 1.3; }\n"
		if s.Outputs["film"] == 0 {
			add.graph += "surface_film.x = select(1.0, surface_film.x, surface_film.x > 0.0);\n"
		}
	}
	if s.Trail != nil {
		helpers, early, last := trailCode(s.Trail)
		add.helpers += helpers
		add.pre += "let track_dx = dpdx(in.world.xz);\nlet track_dy = dpdy(in.world.xz);\n"
		add.graph += early
		late += last
	}
	if s.Interior != nil {
		add.helpers = interiorHelpers(s.Interior)
		add.pre += "let room_pixel = fwidth(surface_uv0);\n"
		late += interiorCode
	}
	if g := s.Glints; g != nil {
		if src, err = glintLobes(src); err != nil {
			return "", add, "", err
		}
		spread := g.Spread
		if spread == 0 {
			spread = .05
		}
		for name, v := range map[string]float32{"DENSITY": g.Density, "SIZE": g.FlakeSize(), "SPREAD": spread, "COLOUR": g.Colour} {
			src = strings.ReplaceAll(src, "GLINT_"+name, wgslFloat(v))
		}
		at := "surface_uv0"
		if s.Triplanar {
			// Sparkles have no pattern that a seam would show, so one plane
			// is enough.
			add.pre += "let glint_axis = abs(in.normal);\nlet glint_side = vec2<bool>(glint_axis.x > max(glint_axis.y, glint_axis.z), glint_axis.y > glint_axis.z);\n"
			plane := func(v string) string {
				return fmt.Sprintf("select(select(%[1]s.xy, %[1]s.xz, glint_side.y), %[1]s.zy, glint_side.x)", v)
			}
			add.pre += "let glint_x = dpdx(in.world);\nlet glint_y = dpdy(in.world);\n"
			late += fmt.Sprintf("let glint_scale = %s;\nlet glint_uv = %s*glint_scale;\nlet glint_dx = %s*glint_scale;\nlet glint_dy = %s*glint_scale;\n",
				wgslFloat(max(s.UVScale, 0)+b2f(s.UVScale == 0)), plane("in.world"), plane("glint_x"), plane("glint_y"))
		} else {
			add.pre += "let glint_dx = dpdx(surface_uv0);\nlet glint_dy = dpdy(surface_uv0);\n"
			if s.Parallax > 0 {
				at += " + parallax_offset"
			}
			late += "let glint_uv = " + at + ";\n"
		}
		late += `var glint_t = in.tangent.xyz - n*dot(n, in.tangent.xyz);
if (dot(glint_t, glint_t) < 1e-8) { glint_t = cross(n, select(vec3<f32>(0.0,1.0,0.0), vec3<f32>(1.0,0.0,0.0), abs(n.y) > 0.9)); }
glint_t = normalize(glint_t);
glints_setup(glint_uv, glint_dx, glint_dy, mat3x3<f32>(glint_t, cross(n, glint_t), n));
`
		add.graph += "glints.amount = 1.0;\n"
	}
	return src, add, late, nil
}

func interiorHelpers(s *gfx.Interior) string {
	src, _ := builtinFile("interior.wgsl")
	window, frame, panes := s.Window, s.Frame, s.Panes
	if window == (mgl32.Vec4{}) {
		window = mgl32.Vec4{.14, .24, .86, .88}
	}
	if frame == (mgl32.Vec3{}) {
		frame = mgl32.Vec3{.78, .78, .76}
	}
	vec := func(v ...float32) string {
		out := fmt.Sprintf("vec%d<f32>(", len(v))
		for i, x := range v {
			if i > 0 {
				out += ","
			}
			out += wgslFloat(x)
		}
		return out + ")"
	}
	return strings.NewReplacer("ROOM_SIZE", vec(s.Size[:]...), "ROOM_WINDOW", vec(window[:]...), "ROOM_PANES", vec(float32(max(panes[0], 1)), float32(max(panes[1], 1))),
		"ROOM_LIT", vec(s.Lit, s.LitByDay), "ROOM_GLOW", wgslFloat(s.Glow), "ROOM_CURTAINS", wgslFloat(s.Curtains), "ROOM_SEED", fmt.Sprintf("%du", s.Seed)).Replace(src) +
		"const ROOM_FRAME: vec3<f32> = " + vec(frame[:]...) + ";\n"
}

// interiorCode puts panes and what is behind them into the material. The
// panes are smooth glass, so they mirror the sky and, where rays are
// traced, the street.
const interiorCode = `{
    let up = geometric;
    let right = normalize(in.tangent.xyz - up*dot(up, in.tangent.xyz) + vec3<f32>(1e-9,0.0,0.0));
    let high = cross(up, right) * (in.tangent.w * side);
    let to_eye = normalize(frame.camera_pos.xyz - in.world);
    let eye = vec3<f32>(dot(to_eye,right), dot(to_eye,high), dot(to_eye,up));
    let to_sun = -frame.sun_dir.xyz;
    let sun = vec3<f32>(dot(to_sun,right), dot(to_sun,high), dot(to_sun,up));
    let sky = textureSampleLevel(env_irradiance, clamp_sampler, up, 0, 0.0).rgb * frame.env.x;
    let open_sky = textureSampleLevel(env_irradiance, clamp_sampler, vec3<f32>(0.0,1.0,0.0), 0, 0.0).rgb * frame.env.x + frame.sun_color.rgb * max(to_sun.y, 0.0);
    // Colours a 64th apart are other buildings; the offset keeps round
    // values away from the border between two.
    let shade_of = vec3<u32>(max(in.color.rgb, vec3<f32>(0.0)) * 64.0 + 0.27);
    var sunny = vec3<f32>(0.0);
    let view = interior_view(surface_uv0, room_pixel, eye, sun, frame.sun_color.rgb, sky, open_sky, shade_of.x + shade_of.y*1024u + shade_of.z*1048576u, &sunny);
    if (any(sunny > vec3<f32>(0.001))) {
        sunny *= sun_shadow(in.world, up, -(frame.view * vec4<f32>(in.world, 1.0)).z, shadow_spin(in.clip.xy));
    }
    albedo = mix(mix(albedo * (1.0 - 0.35*view.reveal), ROOM_FRAME, view.bars), vec3<f32>(0.01), view.glass);
    metallic *= 1.0 - max(view.bars, view.glass);
    raw = mix(mix(raw, 0.4, view.bars), 0.05, view.glass);
    if (view.reveal > 0.5) { n = normalize(right*view.side.x + high*view.side.y); }
    if (view.bars > 0.5) { n = up; }
    if (view.glass > 0.5) { n = normalize(up + right*view.tilt.x + high*view.tilt.y); }
    let through = 0.94 * (1.0 - 0.96*pow(1.0 - clamp(eye.z, 0.0, 1.0), 5.0));
    emission = mix(emission * (1.0 - view.bars), (view.radiance + sunny) * through, view.glass);
}
`

func b2f(b bool) float32 {
	if b {
		return 1
	}
	return 0
}

// glintLobes makes the base layer's highlight from point-like lights break
// into flakes.
func glintLobes(src string) (string, error) {
	const include, lobe = `#include "pbr.wgsl"`, "let spec = d_ggx(nh, a) *"
	pbr, _ := builtinFile("pbr.wgsl")
	glints, _ := builtinFile("glints.wgsl")
	if !strings.Contains(src, include) || strings.Count(pbr, lobe) != 1 {
		return "", errors.New("render: no highlight to break into glints")
	}
	pbr = strings.Replace(pbr, lobe, "let spec = glint_lobe(h, d_ggx(nh, a)) *", 1)
	return strings.Replace(src, include, pbr+glints, 1), nil
}
