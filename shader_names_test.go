package render

import (
	"path"
	"regexp"
	"strings"
	"testing"
)

// Browsers compile the shaders with their own WGSL compilers, which refuse
// words the language reserves and a name declared twice in one block. Ours
// accepts both, so only this test sees them.
func TestShaderNamesInBrowsers(t *testing.T) {
	reserved := map[string]bool{}
	for w := range strings.FieldsSeq(`NULL Self abstract active alignas alignof as asm asm_fragment async
		attribute auto await become cast catch class co_await co_return co_yield coherent column_major common
		compile compile_fragment concept const_cast consteval constexpr constinit crate debugger decltype delete
		demote demote_to_helper do dynamic_cast enum explicit export extends extern external fallthrough filter
		final finally friend from fxgroup get goto groupshared highp impl implements import inline instanceof
		interface layout lowp macro macro_rules match mediump meta mod module move mut mutable namespace new nil
		noexcept noinline nointerpolation non_coherent noncoherent noperspective null nullptr of operator package
		packoffset partition pass patch pixelfragment precise precision premerge priv protected pub public
		readonly ref regardless register reinterpret_cast require resource restrict self set shared sizeof smooth
		snorm static static_assert static_cast std subroutine super target template this thread_local throw trait
		try type typedef typeid typename typeof union unless unorm unsafe unsized use using varying virtual
		volatile wgsl where with writeonly yield`) {
		reserved[w] = true
	}
	declared := regexp.MustCompile(`(for\s*\(\s*)?\b(?:let|var|const)\b(?:<[^>]*>)?\s+(\w+)|\b(?:fn|struct|alias|override)\s+(\w+)|\b(\w+)\s*:|[{}]`)
	files, err := builtinShaders.ReadDir("shaders")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		src, err := builtinShaders.ReadFile(path.Join("shaders", f.Name()))
		if err != nil {
			t.Fatal(err)
		}
		blocks := []map[string]bool{{}}
		conditional := 0
		for i, line := range strings.Split(string(src), "\n") {
			line, _, _ = strings.Cut(line, "//")
			if d := strings.TrimSpace(line); strings.HasPrefix(d, "#") {
				if strings.HasPrefix(d, "#if") {
					conditional++
				} else if strings.HasPrefix(d, "#endif") {
					conditional--
				}
				continue
			}
			for _, m := range declared.FindAllStringSubmatch(line, -1) {
				switch m[0] {
				case "{":
					blocks = append(blocks, map[string]bool{})
					continue
				case "}":
					if len(blocks) > 1 {
						blocks = blocks[:len(blocks)-1]
					}
					continue
				}
				if name := m[2] + m[3] + m[4]; reserved[name] {
					t.Errorf("%s:%d: %q is a reserved word", f.Name(), i+1, name)
				}
				// A for loop's variable is its own, and only one side of a
				// condition is compiled.
				if m[2] == "" || m[1] != "" || conditional > 0 || len(blocks) == 1 {
					continue
				}
				if block := blocks[len(blocks)-1]; block[m[2]] {
					t.Errorf("%s:%d: %q is declared twice", f.Name(), i+1, m[2])
				} else {
					block[m[2]] = true
				}
			}
		}
	}
}
