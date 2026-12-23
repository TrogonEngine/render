package render

import (
	"testing"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

type samplerRecorder struct {
	*null.Device
	samplers map[string]gfx.SamplerDesc
}

func (d *samplerRecorder) CreateSampler(desc *gfx.SamplerDesc) (gfx.SamplerID, error) {
	d.samplers[desc.Label] = *desc
	return d.Device.CreateSampler(desc)
}

func TestMaterialAnisotropy(t *testing.T) {
	d := &samplerRecorder{null.New(null.Config{}), make(map[string]gfx.SamplerDesc)}
	if _, err := New(d, Config{MaterialAnisotropy: 17}); err == nil {
		t.Fatal("accepted unsupported sample count")
	}
	r, err := New(d, Config{MaterialAnisotropy: 8, NoBackgroundPrewarm: true})
	if err != nil {
		t.Fatal(err)
	}
	defer closeAll(t, r, d.Device)
	mat := d.samplers["material"]
	if mat.Anisotropy != 8 || mat.Filter != gfx.FilterLinear || mat.MipFilter != gfx.FilterLinear {
		t.Fatalf("material sampler: %+v", mat)
	}
	for name, samp := range d.samplers {
		if name != "material" && samp.Anisotropy > 1 {
			t.Errorf("changed %s sampler", name)
		}
	}
}
