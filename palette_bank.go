package render

import (
	"bytes"
	"errors"
	"hash/maphash"

	"github.com/trogonengine/core/contracts/gfx"
)

// A bounded dictionary for ordinary FramePacket producers. Hashes only
// select candidates. A match requires every matrix byte to be identical.
type paletteBank struct {
	seed                       maphash.Seed
	slots                      map[uint64]int
	samples                    []byte
	stride, capacity, uploaded int
}

func (b *paletteBank) reset(stride int) {
	if b.slots == nil {
		b.slots = make(map[uint64]int)
		b.seed = maphash.MakeSeed()
	}
	clear(b.slots)
	b.samples = b.samples[:0]
	b.stride, b.uploaded = stride, 0
}

func (b *paletteBank) encode(data, controls []byte, limit int) bool {
	for at := 0; at < len(data); at += b.stride {
		sample := data[at : at+b.stride]
		hash := maphash.Bytes(b.seed, sample)
		slot, ok := b.slots[hash]
		if ok {
			if !bytes.Equal(b.samples[slot:slot+b.stride], sample) {
				return false
			}
		} else {
			if len(b.samples) >= limit {
				return false
			}
			slot = len(b.samples)
			b.slots[hash] = slot
			b.samples = append(b.samples, sample...)
		}
		putF32(controls[16*(1+at/b.stride):], float32(slot/b.stride))
	}
	return true
}

// Only try dense updates. Probe different joints across the packet so
// stationary crowds and small edits keep the resident range writer.
func densePalettes(old, data []byte) bool {
	if len(old) < len(data) {
		return true
	}
	changes := 0
	for i := range 16 {
		at := i * (len(data)/jointStride - 1) / 15 * jointStride
		if !bytes.Equal(old[at:at+jointStride], data[at:at+jointStride]) {
			changes++
		}
	}
	return changes >= 8
}

func (a *posePlayback) gather(r *Renderer, p *gfx.FramePacket, data []byte) (bool, error) {
	count, n := len(p.Palettes), len(p.Joints)
	if a.clip != nil || a.failed || count < 64 || n < 2048 || n > gfx.MaxFrameJoints || r.dev.Caps().Backend != gfx.BackendVulkan || !densePalettes(r.jointData, data) {
		return false, nil
	}
	joints := int(p.Palettes[0].Count)
	if joints < 4 || n != joints*count || r.limits.MaxStorageBuffersPerShaderStage < 3 || uint64(len(data)) > r.cullLimit() || uint64((n+63)/64) > r.limits.MaxComputeWorkgroupsPerDimension || r.checkWorkgroup("palette gather", 64, 1) != nil {
		return false, nil
	}
	for i, palette := range p.Palettes {
		if int(palette.First) != i*joints || int(palette.Count) != joints {
			return false, nil
		}
	}
	// Always save at least three quarters of the matrix transfer.
	stride := joints * jointStride
	limit := min(256, count/4) * stride
	b := &a.bank
	length := 16 * (count + 1)
	if length > cap(a.controls) || limit > b.capacity {
		a.releaseCompute(r)
		a.controls = make([]byte, length)
		b.capacity = limit
	}
	a.controls = a.controls[:length]
	if b.stride != stride {
		b.reset(stride)
	}
	if !b.encode(data, a.controls, limit) {
		// A full dictionary from older frames can be replaced. Never
		// rescan a packet that overflowed an empty dictionary.
		retry := b.uploaded > 0
		b.reset(stride)
		if !retry || !b.encode(data, a.controls, limit) {
			b.reset(stride)
			return false, nil
		}
	}
	if err := a.ensure(r); err != nil {
		a.releaseCompute(r)
		if errors.Is(err, gfx.ErrDeviceLost) {
			return false, err
		}
		a.failed = true
		r.log.Warn("render: falling back to joint uploads", "err", err)
		return false, nil
	}
	if b.uploaded < len(b.samples) {
		tail := b.samples[b.uploaded:]
		if err := r.dev.WriteBuffer(a.samples, uint64(b.uploaded), tail); err != nil {
			return false, err
		}
		a.stats.ClipBytes = uint64(len(tail))
		b.uploaded = len(b.samples)
	}
	putFloats(a.controls, []float32{0, float32(joints), 0, float32(n)})
	if err := r.dev.WriteBuffer(a.input, 0, a.controls); err != nil {
		return false, err
	}
	a.stats.GPU, a.stats.Actors, a.stats.Joints = true, uint32(count), uint32(n)
	a.stats.ControlBytes, a.stats.Gathered = uint64(length), uint32(count)
	r.jointData = append(r.jointData[:0], data...)
	return true, nil
}
