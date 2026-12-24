//go:build !rust && !(js && wasm)

package wgpu

import (
	"encoding/binary"
	"testing"
	"time"
)

func TestTimestampPrecision(t *testing.T) {
	var data [32]byte
	for i, v := range []uint64{1 << 60, 1<<60 + 7, 123, 133} {
		binary.LittleEndian.PutUint64(data[8*i:], v)
	}
	var dst [2]time.Duration
	if err := decodeTimes(data[:], 1.5, dst[:]); err != nil || dst != [2]time.Duration{11, 15} {
		t.Fatal(err, dst)
	}
	binary.LittleEndian.PutUint64(data[8:], 1)
	if decodeTimes(data[:], 1, dst[:]) == nil {
		t.Fatal("accepted reversed timestamps")
	}
}
