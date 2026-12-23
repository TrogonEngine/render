package render

import (
	"os"
	"testing"

	"github.com/trogonengine/core/contracts/gfx"
)

func TestVulkanComputeParity(t *testing.T) { checkComputeParity(t, gfx.BackendVulkan) }
func TestDX12ComputeParity(t *testing.T)   { checkComputeParity(t, gfx.BackendDX12) }
func TestMetalComputeParity(t *testing.T)  { checkComputeParity(t, gfx.BackendMetal) }

func checkComputeParity(t *testing.T, backend gfx.Backend) {
	if testing.Short() || os.Getenv("GOD3_GFX_BACKEND") != string(backend) {
		t.Skipf("select GOD3_GFX_BACKEND=%s for native compute readback", backend)
	}
	t.Run("GPUEmitters", checkGPUEmitters)
	t.Run("ParticleLighting", checkParticleLighting)
	t.Run("ClusterLists", func(t *testing.T) { checkClusterLists(t, backend) })
	t.Run("RankedLights", func(t *testing.T) { checkRankedLights(t, backend) })
	t.Run("Reference", checkReference)
}
