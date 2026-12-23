package main

import (
	"strings"
	"testing"
)

func TestCheckAdapters(t *testing.T) {
	const report = "backend=metal type=integrated-gpu adapter=\"Apple M3\" driver=\"Metal API\" clamped=0\n"
	const parent = "--- PASS: TestGPU (0.25s)\n"
	const child = "    --- PASS: TestGPU/read (0.02s)\n"
	s := suite{tests: []string{"TestGPU"}, subtests: []string{"TestGPU/read"}}
	log := report + parent + child
	if _, err := s.check(log+report, "metal"); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{
		strings.Replace(log, "integrated-gpu", "cpu", 1),
		strings.Replace(log, "Apple M3", "Apple Paravirtual device", 1),
		strings.Replace(log, "Apple M3", "WARP", 1),
		strings.Replace(log, "Apple M3", "", 1),
		log + "--- PASS: TestOther (0.15s)\n",
		parent + child, strings.Replace(log, "metal", "dx12", 1), log + strings.Replace(report, "M3", "M4", 1),
		log + parent, log + "--- SKIP: TestGPU/write (0.00s)\n", report + parent,
		report + child, report + parent + "diagnostic: " + child,
	} {
		if _, err := s.check(invalid, "metal"); err == nil {
			t.Error("accepted incomplete or inconsistent results", invalid)
		}
	}
}

func TestNativeGraphicsCoverage(t *testing.T) {
	for _, backend := range []string{"Vulkan", "DX12", "Metal"} {
		byPkg := map[string]map[string]int{}
		for _, s := range nativeSuites(backend) {
			names := map[string]int{}
			byPkg[s.pkg] = names
			for _, test := range s.subtests {
				names[test]++
			}
			for _, test := range s.tests {
				names[test]++
			}
		}
		for pkg, required := range map[string][]string{
			".": {
				"Test" + backend + "ComputeParity", "TestAutomaticGISettleAndUnload",
				"Test" + backend + "ComputeParity/AutomaticGI",
				"Test" + backend + "ComputeParity/GPUEmitters",
				"Test" + backend + "ComputeParity/ClusterLists",
				"Test" + backend + "ComputeParity/Reference",
				"TestShadowedFogBeams", "TestGlossyReflection", "TestFrostedPanes",
				"TestSkinDiffusion", "TestCharacterOptics",
				"TestTemporalTransparentLayers", "TestTemporalTransparentTransitions", "TestTemporalTransparentMixed",
				"TestTemporalTransparentFourLayers", "TestTemporalTransparentLayerLimit", "TestTemporalTransparentMixedOverflow",
			},
			"./dynamicgi":          {"Test" + backend + "ProbeEnvironment"},
			"./dynamicgi/cmd/room": {"Test" + backend + "AutomaticRoom", "Test" + backend + "MeshLighting", "Test" + backend + "DiagonalPartition"},
		} {
			for _, name := range required {
				if byPkg[pkg][name] != 1 {
					t.Errorf("%s needs one %s in %s", backend, name, pkg)
				}
			}
		}
	}
}
