// Package wgsl reads the declarations of the engine's WGSL subset and
// computes their memory layout, so Go structs and bind-group layouts can be
// generated from the shaders instead of kept in sync by hand (§6: GPU-facing
// structs are generated, never hand-synced; §15.12).
//
// It understands struct declarations and resource variables
// (@group(g) @binding(b) var...). Everything else (functions, constants,
// preprocessor lines) is skipped. Layout follows the WGSL host-shareable
// rules: a vec3 is 12 bytes aligned to 16, a struct is aligned to its
// largest member and padded to that alignment. Structs used in uniform
// buffers must also satisfy the uniform rules; [Module.CheckUniform]
// reports where they do not.
//
// tools/gpugen generates the Go side from this package; the renderer runs
// the same parser over its embedded shaders at start-up and refuses to run
// when the generated code is stale.
package wgsl

import (
	"fmt"
	"strconv"
	"strings"
)

// Type is a parsed WGSL type, such as vec4<f32> or array<Light, 8>.
type Type struct {
	Name  string // f32, vec4, mat4x4, array, texture_2d, sampler, or a struct name
	Elem  *Type  // vecN, matCxR, array, texture element
	Count int    // array length
}

func (t *Type) String() string {
	switch {
	case t.Name == "array":
		return fmt.Sprintf("array<%s, %d>", t.Elem, t.Count)
	case t.Elem != nil:
		return fmt.Sprintf("%s<%s>", t.Name, t.Elem)
	}
	return t.Name
}

// Field is a struct member.
type Field struct {
	Name string
	Type *Type
}

// Struct is a struct declaration.
type Struct struct {
	Name   string
	Fields []Field
	File   string
	Line   int
}

// Binding is a resource variable: @group(g) @binding(b) var<space> name: T.
type Binding struct {
	Group, Binding int
	Space          string // "uniform", "storage", "storage,read" or "" for handles
	Name           string
	Type           *Type
	File           string
	Line           int
}

// Module is the declarations of one or more WGSL sources.
type Module struct {
	Structs  []*Struct
	Bindings []*Binding
}

// Struct returns the struct called name, or nil.
func (m *Module) Struct(name string) *Struct {
	for _, s := range m.Structs {
		if s.Name == name {
			return s
		}
	}
	return nil
}

// Parse adds the declarations of src, named file in errors, to m.
func (m *Module) Parse(file, src string) error {
	p := &parser{file: file, toks: tokenize(src)}
	for !p.eof() {
		var attrs []attr
		for p.peek() == "@" {
			a, err := p.attr()
			if err != nil {
				return err
			}
			attrs = append(attrs, a)
		}
		switch p.peek() {
		case "struct":
			s, err := p.structDecl()
			if err != nil {
				return err
			}
			if m.Struct(s.Name) != nil {
				return p.errf("struct %s declared twice", s.Name)
			}
			m.Structs = append(m.Structs, s)
		case "var":
			b, err := p.varDecl(attrs)
			if err != nil {
				return err
			}
			if b != nil {
				m.Bindings = append(m.Bindings, b)
			}
		default:
			p.skipDecl()
		}
	}
	return nil
}

type token struct {
	s    string
	line int
}

// tokenize splits src into identifiers, numbers and punctuation, dropping
// comments and preprocessor lines.
func tokenize(src string) []token {
	var out []token
	line := 1
	for i := 0; i < len(src); {
		c := src[i]
		switch {
		case c == '\n':
			line++
			i++
		case c == ' ' || c == '\t' || c == '\r':
			i++
		case c == '#' && atLineStart(src, i):
			for i < len(src) && src[i] != '\n' {
				i++
			}
		case strings.HasPrefix(src[i:], "//"):
			for i < len(src) && src[i] != '\n' {
				i++
			}
		case strings.HasPrefix(src[i:], "/*"):
			end := strings.Index(src[i+2:], "*/")
			if end < 0 {
				end = len(src) - i - 2
			}
			line += strings.Count(src[i:i+2+end], "\n")
			i += end + 4
		case isIdent(c) || c >= '0' && c <= '9':
			j := i
			for j < len(src) && (isIdent(src[j]) || src[j] >= '0' && src[j] <= '9' || src[j] == '.') {
				j++
			}
			out = append(out, token{src[i:j], line})
			i = j
		default:
			out = append(out, token{src[i : i+1], line})
			i++
		}
	}
	return out
}

func atLineStart(src string, i int) bool {
	for j := i - 1; j >= 0; j-- {
		switch src[j] {
		case '\n':
			return true
		case ' ', '\t':
		default:
			return false
		}
	}
	return true
}

func isIdent(c byte) bool { return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }

type parser struct {
	file string
	toks []token
	pos  int
}

type attr struct {
	name string
	args []string
}

func (p *parser) eof() bool { return p.pos >= len(p.toks) }

func (p *parser) peek() string {
	if p.eof() {
		return ""
	}
	return p.toks[p.pos].s
}

func (p *parser) line() int {
	if p.eof() {
		if len(p.toks) == 0 {
			return 1
		}
		return p.toks[len(p.toks)-1].line
	}
	return p.toks[p.pos].line
}

func (p *parser) next() string {
	s := p.peek()
	p.pos++
	return s
}

func (p *parser) errf(format string, args ...any) error {
	return fmt.Errorf("%s:%d: %s", p.file, p.line(), fmt.Sprintf(format, args...))
}

func (p *parser) expect(s string) error {
	if got := p.next(); got != s {
		p.pos--
		return p.errf("want %q, got %q", s, got)
	}
	return nil
}

func (p *parser) attr() (attr, error) {
	p.next() // @
	a := attr{name: p.next()}
	if p.peek() == "(" {
		p.next()
		for p.peek() != ")" {
			if p.eof() {
				return a, p.errf("unterminated attribute @%s", a.name)
			}
			if t := p.next(); t != "," {
				a.args = append(a.args, t)
			}
		}
		p.next()
	}
	return a, nil
}

// typ parses a type: name, name<T>, name<T, N>.
func (p *parser) typ() (*Type, error) {
	name := p.next()
	if name == "" || !isIdent(name[0]) {
		p.pos--
		return nil, p.errf("want a type, got %q", name)
	}
	t := &Type{Name: name}
	if p.peek() != "<" {
		return t, nil
	}
	p.next()
	if name == "ptr" {
		return nil, p.errf("pointer types are not supported in declarations")
	}
	elem, err := p.typ()
	if err != nil {
		return nil, err
	}
	t.Elem = elem
	if p.peek() == "," {
		p.next()
		n := p.next()
		if name == "array" {
			v, err := strconv.Atoi(strings.TrimSuffix(strings.TrimSuffix(n, "u"), "i"))
			if err != nil {
				return nil, p.errf("array length %q is not a number", n)
			}
			t.Count = v
		}
	}
	if err := p.expect(">"); err != nil {
		return nil, err
	}
	return t, nil
}

func (p *parser) structDecl() (*Struct, error) {
	line := p.line()
	p.next() // struct
	s := &Struct{Name: p.next(), File: p.file, Line: line}
	if err := p.expect("{"); err != nil {
		return nil, err
	}
	for p.peek() != "}" {
		if p.eof() {
			return nil, p.errf("unterminated struct %s", s.Name)
		}
		for p.peek() == "@" {
			a, err := p.attr()
			if err != nil {
				return nil, err
			}
			if a.name == "align" || a.name == "size" {
				return nil, p.errf("struct %s: @%s is not supported", s.Name, a.name)
			}
		}
		name := p.next()
		if err := p.expect(":"); err != nil {
			return nil, err
		}
		t, err := p.typ()
		if err != nil {
			return nil, err
		}
		s.Fields = append(s.Fields, Field{Name: name, Type: t})
		if p.peek() == "," {
			p.next()
		}
	}
	p.next()
	if p.peek() == ";" {
		p.next()
	}
	return s, nil
}

// varDecl parses a module-scope variable. Only resource variables (with
// @group and @binding) are returned.
func (p *parser) varDecl(attrs []attr) (*Binding, error) {
	line := p.line()
	p.next() // var
	b := &Binding{Group: -1, Binding: -1, File: p.file, Line: line}
	if p.peek() == "<" {
		p.next()
		var parts []string
		for p.peek() != ">" {
			if p.eof() {
				return nil, p.errf("unterminated address space")
			}
			if t := p.next(); t != "," {
				parts = append(parts, t)
			}
		}
		p.next()
		b.Space = strings.Join(parts, ",")
	}
	b.Name = p.next()
	if err := p.expect(":"); err != nil {
		return nil, err
	}
	t, err := p.typ()
	if err != nil {
		return nil, err
	}
	b.Type = t
	for p.peek() != ";" && !p.eof() {
		p.next()
	}
	p.next()
	for _, a := range attrs {
		if len(a.args) != 1 {
			continue
		}
		v, err := strconv.Atoi(strings.TrimSuffix(a.args[0], "u"))
		if err != nil {
			continue
		}
		switch a.name {
		case "group":
			b.Group = v
		case "binding":
			b.Binding = v
		}
	}
	if b.Group < 0 || b.Binding < 0 {
		return nil, nil // a private or workgroup variable
	}
	return b, nil
}

// skipDecl skips one declaration: up to a ';' at depth 0, or a balanced
// '{...}' block.
func (p *parser) skipDecl() {
	depth := 0
	for !p.eof() {
		switch p.next() {
		case "{":
			depth++
		case "}":
			depth--
			if depth <= 0 {
				return
			}
		case ";":
			if depth == 0 {
				return
			}
		}
	}
}
