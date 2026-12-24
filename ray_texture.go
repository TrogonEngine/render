package render

import "github.com/trogonengine/core/contracts/gfx"

// A ray hit can sample any scene material, independent of the current
// draw's bindings. Each distinct uploaded texture gets one filtered tile
// in the existing ray storage buffer, after the immutable UV and alpha data.
const rayTileBytes = 128 * 128 * 4

type raySource struct {
	texture gfx.TextureID
	root    gfx.BufferID // virtual base only, supplies immutable root dimensions
}
type rayTile struct {
	source raySource
	offset uint64
}

type rayTiles struct {
	layout gfx.BindGroupLayoutID
	pipe   gfx.PipelineID
	jobs   []rayTile
	end    uint64
}

func (t *rayTiles) prepare(start, align, limit uint64, keys []coverageKey, headers map[coverageKey]uint32, data []byte) {
	t.jobs = t.jobs[:0]
	t.end = start
	seen := make(map[raySource]uint32)
	align = max(align, 4)
	for _, k := range keys {
		for channel, id := range k.maps {
			if id == 0 {
				continue
			}
			source := raySource{texture: id}
			if channel == 0 {
				source.root = k.root
			}
			offset, ok := seen[source]
			if !ok {
				next := (t.end + align - 1) / align * align
				if next+rayTileBytes > limit {
					continue
				}
				t.jobs = append(t.jobs, rayTile{source, next})
				t.end = next + rayTileBytes
				offset = uint32(next / 4)
				seen[source] = offset
			}
			putU32(data[4*(int(headers[k])+7+channel):], offset)
		}
	}
}

// Leave jobs pending until submission succeeds. A discarded frame can then
// reconstruct all the tiles even when the material table itself was reused.
func (t *rayTiles) encode(r *Renderer, buffer gfx.BufferID) error {
	if len(t.jobs) == 0 {
		return nil
	}
	if t.layout == 0 {
		desc := layoutRayTextureCompute()
		layout, err := r.dev.CreateBindGroupLayout(&desc)
		if err != nil {
			return err
		}
		t.layout = layout
	}
	if t.pipe == 0 {
		if err := r.computePipelines("ray_texture_compute.wgsl", "rt.texture", []gfx.BindGroupLayoutID{t.layout}, map[string]*gfx.PipelineID{"cs_tile": &t.pipe}); err != nil {
			return err
		}
	}
	r.cmds.BeginCompute()
	r.cmds.SetPipeline(t.pipe)
	for _, job := range t.jobs {
		params := job.source.root
		if params == 0 {
			params = r.defMat.uniform
		}
		b := rayTextureComputeBindings{SourceMap: job.source.texture, TileMaterial: params, SourceSampler: r.shared.matSampler, Tile: buffer}
		entries := b.entries()
		entries[2].Offset, entries[2].Size = job.offset, rayTileBytes
		group, err := r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "rt.texture", Layout: t.layout, Entries: entries})
		if err != nil {
			return err
		}
		r.Defer(group.Resource())
		r.cmds.SetBindGroup(0, group)
		r.cmds.Dispatch(16, 16, 1)
	}
	r.cmds.EndPass()
	return nil
}
