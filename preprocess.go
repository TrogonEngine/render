package render

import (
	"fmt"
	"strings"
)

// preprocess applies #ifdef NAME, #ifndef NAME, #else and #endif lines to a
// WGSL source. Directive lines and dropped lines become empty lines, so line
// numbers in shader compiler errors still match the source. Nesting is
// allowed. #include arrives with the asset pipeline (M2).
func preprocess(src string, defined func(name string) bool) (string, error) {
	type frame struct{ active, parentActive, sawElse bool }
	var (
		stack []frame
		out   strings.Builder
	)
	active := true
	out.Grow(len(src))
	for n, line := range strings.SplitAfter(src, "\n") {
		trimmed := strings.TrimSpace(line)
		directive, arg, _ := strings.Cut(trimmed, " ")
		arg = strings.TrimSpace(arg)
		nl := ""
		if strings.HasSuffix(line, "\n") {
			nl = "\n"
		}
		switch directive {
		case "#ifdef", "#ifndef":
			if arg == "" {
				return "", fmt.Errorf("line %d: %s needs a name", n+1, directive)
			}
			cond := defined(arg) == (directive == "#ifdef")
			stack = append(stack, frame{active: active && cond, parentActive: active})
			active = active && cond
			out.WriteString(nl)
		case "#else":
			if len(stack) == 0 {
				return "", fmt.Errorf("line %d: #else without #ifdef", n+1)
			}
			top := &stack[len(stack)-1]
			if top.sawElse {
				return "", fmt.Errorf("line %d: second #else", n+1)
			}
			top.sawElse = true
			top.active = top.parentActive && !top.active
			active = top.active
			out.WriteString(nl)
		case "#endif":
			if len(stack) == 0 {
				return "", fmt.Errorf("line %d: #endif without #ifdef", n+1)
			}
			active = stack[len(stack)-1].parentActive
			stack = stack[:len(stack)-1]
			out.WriteString(nl)
		default:
			if strings.HasPrefix(trimmed, "#") {
				return "", fmt.Errorf("line %d: unknown directive %q", n+1, directive)
			}
			if active {
				out.WriteString(line)
			} else {
				out.WriteString(nl)
			}
		}
	}
	if len(stack) != 0 {
		return "", fmt.Errorf("%d #ifdef without #endif", len(stack))
	}
	return out.String(), nil
}
