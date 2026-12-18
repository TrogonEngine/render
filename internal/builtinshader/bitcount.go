//go:build !js

package builtinshader

import "fmt"

// The pinned SPIR-V reader used by DX12 and Metal lacks OpBitCount.
// Lower that instruction in the compiler output, keeping the original
// result ID and the source WGSL (including all diagnostics) intact.
// The renderer uses it to index sparse morph deltas with a u32 mask.
// A future signed or vector overload stays on the WGSL path.
func lowerBitCount(words []uint32) ([]uint32, error) {
	const (
		opTypeInt           = 21
		opConstant          = 43
		opFunction          = 54
		opIAdd              = 128
		opISub              = 130
		opIMul              = 132
		opShiftRightLogical = 194
		opBitwiseAnd        = 199
		opBitCount          = 205
	)
	// SPIR-V IDs below the header's bound are reserved by the compiler.
	next := words[3]
	var u32 uint32
	var out []uint32
	var firstFunction, copied int
	var one, two, four, shift, pairs, nibbles, low, lanes uint32
	for i := 5; i < len(words); {
		n, op := int(words[i]>>16), uint16(words[i])
		if n == 0 || n > len(words)-i {
			return nil, fmt.Errorf("invalid SPIR-V instruction at word %d", i)
		}
		switch op {
		case opTypeInt:
			if n == 4 && words[i+2] == 32 && words[i+3] == 0 {
				u32 = words[i+1]
			}
		case opFunction:
			if firstFunction == 0 {
				firstFunction = i
			}
		case opBitCount:
			if n != 4 || firstFunction == 0 {
				return nil, fmt.Errorf("invalid OpBitCount at word %d", i)
			}
			if words[i+1] != u32 {
				return nil, nil
			}
			if out == nil {
				// Constants belong in the global section before the functions.
				out = make([]uint32, 0, len(words)+96)
				out = append(out, words[:firstFunction]...)
				copied = firstFunction
				constant := func(value uint32) uint32 {
					out = append(out, 4<<16|opConstant, u32, next, value)
					next++
					return next - 1
				}
				one, two, four, shift = constant(1), constant(2), constant(4), constant(24)
				pairs, nibbles, low, lanes = constant(0x55555555), constant(0x33333333), constant(0x0f0f0f0f), constant(0x01010101)
			}
			out = append(out, words[copied:i]...)
			copied = i + n
			binary := func(code, a, b uint32) uint32 {
				out = append(out, 5<<16|code, u32, next, a, b)
				next++
				return next - 1
			}
			// Parallel population count. Sum 2-bit, 4-bit and 8-bit
			// fields, then collect all four counts in the high byte.
			id, x := words[i+2], words[i+3]
			odd := binary(opShiftRightLogical, x, one)
			x = binary(opISub, x, binary(opBitwiseAnd, odd, pairs))
			upper := binary(opShiftRightLogical, x, two)
			x = binary(opIAdd, binary(opBitwiseAnd, x, nibbles), binary(opBitwiseAnd, upper, nibbles))
			sum := binary(opIAdd, x, binary(opShiftRightLogical, x, four))
			x = binary(opBitwiseAnd, sum, low)
			x = binary(opIMul, x, lanes)
			out = append(out, 5<<16|opShiftRightLogical, u32, id, x, shift)
		}
		i += n
	}
	if out == nil {
		return words, nil
	}
	out[3] = next
	return append(out, words[copied:]...), nil
}
