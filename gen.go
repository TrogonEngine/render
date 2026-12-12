package render

import (
	"encoding/binary"
	"math"
)

//go:generate go run ./tools/gpugen -dir shaders -out gpu_gen.go -pkg render

// putF32 and putU32 are what the generated Encode methods write with.
func putF32(b []byte, v float32) { binary.LittleEndian.PutUint32(b, math.Float32bits(v)) }
func putU32(b []byte, v uint32)  { binary.LittleEndian.PutUint32(b, v) }
