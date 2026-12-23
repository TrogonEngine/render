// Command qualify runs the native backend tests from the renderer checkout.
// Use the host's native backend. A missing, skipped or substituted test fails qualification.
package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

var bundled, revision string // set at build time by bundle.sh

func main() {
	if err := qualify(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

type suite struct {
	pkg, binary     string
	tests, subtests []string
}

func nativeSuites(backend string) []suite {
	prefix := "Test" + backend
	root := suite{
		pkg: ".", binary: "render",
		tests: []string{
			"TestPlatformDelivery", prefix + "BuiltinParity", "TestAutomaticGISettleAndUnload",
			prefix + "ComputeParity", prefix + "GIReceiverVisibility", prefix + "AdaptiveProbeTiming",
			prefix + "ReferenceAnimatedMotion", "TestMorphedMeshLooksMoved", "TestThinGlass",
			"TestLayeredTransmission", "TestRasterTransparentShadow", "TestOverlappingMotion",
			"TestChannelReflection", "TestAnimatedGraphDecals",
			"TestShadowedFogBeams", "TestGlossyReflection", "TestFrostedPanes",
			"TestSkinDiffusion", "TestCharacterOptics",
			"TestTemporalTransparentLayers", "TestTemporalTransparentTransitions", "TestTemporalTransparentMixed",
			"TestTemporalTransparentFourLayers", "TestTemporalTransparentLayerLimit", "TestTemporalTransparentMixedOverflow",
		},
		subtests: []string{
			"TestLayeredTransmission/off", "TestLayeredTransmission/msaa4x",
			"TestMorphedMeshLooksMoved/skinned=false/off", "TestMorphedMeshLooksMoved/skinned=false/msaa4x",
			"TestMorphedMeshLooksMoved/skinned=true/off", "TestMorphedMeshLooksMoved/skinned=true/msaa4x",
		},
	}
	for _, test := range []string{
		"GPUEmitters", "ParticleLighting", "ClusterLists", "RankedLights", "Reference",
		"ClusterLists/256", "ClusterLists/333", "ClusterLists/512", "ClusterLists/1024",
	} {
		root.subtests = append(root.subtests, prefix+"ComputeParity/"+test)
	}
	return []suite{
		root,
		{pkg: "./wgpu", binary: "wgpu", tests: []string{prefix + "CrossBitCount", "TestWriteTextureRegion"}},
		{pkg: "./virtualtexture", binary: "virtualtexture", tests: []string{"TestSparseTextureReadback"}},
		{pkg: "./dynamicgi", binary: "dynamicgi", tests: []string{prefix + "FilteredProbeHistory", prefix + "TexturedPanel", prefix + "ProbeEnvironment"}},
		{pkg: "./scene2d", binary: "scene2d", tests: []string{"TestLight"}},
		{pkg: "./scenerender", binary: "scenerender", tests: []string{prefix + "VirtualMapFeedback", "TestAnimatedSubmeshStreaming", "TestAnimatedMapFeedback"}},
		{pkg: "./geometrypages", binary: "geometrypages", tests: []string{prefix + "ArchiveStreaming", prefix + "PageFeedback", prefix + "PageInstances"}},
	}
}

func qualify() error {
	backend := map[string]string{"linux": "Vulkan", "windows": "DX12", "darwin": "Metal"}[runtime.GOOS]
	if backend == "" {
		return fmt.Errorf("unsupported qualification host %s", runtime.GOOS)
	}
	var dir, evidence string
	var log io.Writer = os.Stdout
	if bundled == "yes" {
		path, err := os.Executable()
		if err != nil {
			return err
		}
		dir = filepath.Dir(path)
		evidence, err = os.MkdirTemp(dir, "qualify-"+runtime.GOOS+"-*")
		if err != nil {
			return err
		}
		file, err := os.Create(filepath.Join(evidence, "qualify.log"))
		if err != nil {
			return err
		}
		defer file.Close()
		fmt.Println("Saving", file.Name())
		log = io.MultiWriter(os.Stdout, file)
	}
	fmt.Fprintln(log, runtime.GOOS, runtime.GOARCH, runtime.Version(), backend, revision)
	var failure error
	var adapter string
	for _, suite := range nativeSuites(backend) {
		var result bytes.Buffer
		pattern := "^(" + strings.Join(suite.tests, "|") + ")$"
		// Give each case exclusive use of the adapter during pipeline compilation and timing.
		var cmd *exec.Cmd
		if bundled == "yes" {
			exe := filepath.Join(dir, suite.binary+".test")
			if runtime.GOOS == "windows" {
				exe += ".exe"
			}
			cmd = exec.Command(exe, "-test.v", "-test.parallel=1", "-test.timeout=10m", "-test.run="+pattern)
		} else {
			cmd = exec.Command("go", "test", "-count=1", "-parallel=1", "-timeout=10m", "-v", "-run", pattern, suite.pkg)
		}
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOD3_GFX_BACKEND="+strings.ToLower(backend), "TROGON_CROSS_SPIRV=0", "GOGPU_DX12_DXIL=")
		if evidence != "" {
			cmd.Env = append(cmd.Env, "TROGON_PARITY_DIR="+evidence)
		}
		cmd.Stdout = io.MultiWriter(log, &result)
		cmd.Stderr = cmd.Stdout
		if err := cmd.Run(); err != nil {
			failure = errors.Join(failure, fmt.Errorf("%s: %w", suite.binary, err))
			continue
		}
		report, err := suite.check(result.String(), strings.ToLower(backend))
		if err != nil {
			failure = errors.Join(failure, fmt.Errorf("%s: %w", suite.binary, err))
		} else if adapter == "" {
			adapter = report
		} else if report != adapter {
			failure = errors.Join(failure, fmt.Errorf("%s: adapter changed: %s", suite.binary, report))
		}
	}
	if failure != nil {
		fmt.Fprintln(log, "Qualification failed", failure)
		return failure
	}
	fmt.Fprintln(log, "Qualification passed")
	return nil
}

// Each executable must identify the same adapter as the physical delivery test.
var adapterReport = regexp.MustCompile(`backend=\S+ type=\S+ adapter=".*?" driver=".*?" clamped=`)

func (s suite) check(log, backend string) (string, error) {
	reports := adapterReport.FindAllString(log, -1)
	if len(reports) == 0 {
		return "", errors.New("missing adapter report")
	}
	for _, line := range reports {
		if !strings.HasPrefix(line, "backend="+backend+" ") || line != reports[0] {
			return "", fmt.Errorf("inconsistent adapter report: %s", line)
		}
	}
	passed := make(map[string]int)
	for line := range strings.Lines(log) {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "--- SKIP:") || strings.HasPrefix(line, "--- FAIL:") {
			return "", errors.New(line)
		}
		if name, ok := strings.CutPrefix(line, "--- PASS: "); ok {
			if test, _, ok := strings.Cut(name, " ("); ok {
				passed[test]++
			}
		}
	}
	for _, group := range [][]string{s.tests, s.subtests} {
		for _, name := range group {
			if passed[name] != 1 {
				return "", fmt.Errorf("expected one pass for %s, got %d", name, passed[name])
			}
		}
	}
	return reports[0], nil
}
