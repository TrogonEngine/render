package wgsl

import "fmt"

// FieldLayout is where one struct member lives.
type FieldLayout struct {
	Name   string
	Offset int
	Size   int
}

// StructLayout is a struct's size, alignment and member offsets.
type StructLayout struct {
	Name   string
	Size   int
	Align  int
	Fields []FieldLayout
}

// Equal reports whether two layouts are the same.
func (l StructLayout) Equal(o StructLayout) bool {
	if l.Name != o.Name || l.Size != o.Size || l.Align != o.Align || len(l.Fields) != len(o.Fields) {
		return false
	}
	for i := range l.Fields {
		if l.Fields[i] != o.Fields[i] {
			return false
		}
	}
	return true
}

func roundUp(a, n int) int { return (n + a - 1) / a * a }

// SizeAlign returns a type's size and alignment under the host-shareable
// layout rules.
func (m *Module) SizeAlign(t *Type) (size, align int, err error) {
	switch t.Name {
	case "f32", "i32", "u32":
		return 4, 4, nil
	case "f16":
		return 0, 0, fmt.Errorf("f16 is not supported")
	case "vec2":
		return 8, 8, m.scalarElem(t)
	case "vec3":
		return 12, 16, m.scalarElem(t)
	case "vec4":
		return 16, 16, m.scalarElem(t)
	case "mat4x4":
		return 64, 16, m.scalarElem(t)
	case "mat3x3":
		return 48, 16, m.scalarElem(t)
	case "mat2x2":
		return 16, 8, m.scalarElem(t)
	case "array":
		if t.Count <= 0 {
			return 0, 0, fmt.Errorf("runtime-sized arrays are not supported")
		}
		es, ea, err := m.SizeAlign(t.Elem)
		if err != nil {
			return 0, 0, err
		}
		stride := roundUp(ea, es)
		return stride * t.Count, ea, nil
	}
	s := m.Struct(t.Name)
	if s == nil {
		return 0, 0, fmt.Errorf("unknown type %s", t.Name)
	}
	l, err := m.Layout(s)
	if err != nil {
		return 0, 0, err
	}
	return l.Size, l.Align, nil
}

func (m *Module) scalarElem(t *Type) error {
	if t.Elem == nil || t.Elem.Name != "f32" && t.Elem.Name != "u32" && t.Elem.Name != "i32" {
		return fmt.Errorf("%s: element must be f32, u32 or i32", t)
	}
	return nil
}

// Layout computes a struct's layout.
func (m *Module) Layout(s *Struct) (StructLayout, error) {
	l := StructLayout{Name: s.Name, Align: 1}
	off := 0
	for _, f := range s.Fields {
		size, align, err := m.SizeAlign(f.Type)
		if err != nil {
			return l, fmt.Errorf("%s:%d: struct %s, field %s: %w", s.File, s.Line, s.Name, f.Name, err)
		}
		off = roundUp(align, off)
		l.Fields = append(l.Fields, FieldLayout{Name: f.Name, Offset: off, Size: size})
		off += size
		l.Align = max(l.Align, align)
	}
	l.Size = roundUp(l.Align, off)
	return l, nil
}

// CheckUniform reports whether a struct can be used in the uniform address
// space with the host-shareable layout: every array stride and every
// nested struct's size and alignment must be multiples of 16.
func (m *Module) CheckUniform(s *Struct) error {
	for _, f := range s.Fields {
		if err := m.checkUniformType(f.Type); err != nil {
			return fmt.Errorf("%s:%d: struct %s, field %s: %w", s.File, s.Line, s.Name, f.Name, err)
		}
	}
	return nil
}

func (m *Module) checkUniformType(t *Type) error {
	switch t.Name {
	case "array":
		es, ea, err := m.SizeAlign(t.Elem)
		if err != nil {
			return err
		}
		if roundUp(ea, es)%16 != 0 {
			return fmt.Errorf("%s: element stride %d is not a multiple of 16 (uniform rule)", t, roundUp(ea, es))
		}
		return m.checkUniformType(t.Elem)
	case "f32", "i32", "u32", "vec2", "vec3", "vec4", "mat4x4", "mat3x3", "mat2x2":
		return nil
	}
	s := m.Struct(t.Name)
	if s == nil {
		return fmt.Errorf("unknown type %s", t.Name)
	}
	l, err := m.Layout(s)
	if err != nil {
		return err
	}
	if l.Size%16 != 0 {
		return fmt.Errorf("struct %s has size %d, not a multiple of 16 (uniform rule)", s.Name, l.Size)
	}
	return m.CheckUniform(s)
}

// HostStructs returns the structs reachable from uniform and storage
// bindings, in declaration order: the ones that cross from Go to the GPU.
func (m *Module) HostStructs() ([]*Struct, error) {
	used := map[string]bool{}
	var visit func(t *Type) error
	visit = func(t *Type) error {
		for t.Name == "array" {
			t = t.Elem
		}
		s := m.Struct(t.Name)
		if s == nil || used[s.Name] {
			return nil
		}
		used[s.Name] = true
		for _, f := range s.Fields {
			if err := visit(f.Type); err != nil {
				return err
			}
		}
		return nil
	}
	for _, b := range m.Bindings {
		if b.Space == "" {
			continue
		}
		if err := visit(b.Type); err != nil {
			return nil, err
		}
		if s := m.Struct(b.Type.Name); s != nil && b.Space == "uniform" {
			if err := m.CheckUniform(s); err != nil {
				return nil, err
			}
		}
	}
	var out []*Struct
	for _, s := range m.Structs {
		if used[s.Name] {
			out = append(out, s)
		}
	}
	return out, nil
}
