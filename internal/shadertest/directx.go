// Package shadertest checks generated shaders with optional external compilers.
package shadertest

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/trogonengine/shader/ir"
)

// HLSL checks the generated source with DXC. The native DX12 path uses
// FXC at 5.1, so this separate 6.0 check cannot qualify a device.
func HLSL(t *testing.T, stage ir.ShaderStage, entry, source string) {
	t.Helper()
	if os.Getenv("TROGON_DXC_DIR") == "" {
		return
	}
	var profile string
	switch stage {
	case ir.StageVertex:
		profile = "vs_6_0"
	case ir.StageFragment:
		profile = "ps_6_0"
	case ir.StageCompute:
		profile = "cs_6_0"
	default:
		t.Fatalf("unsupported DXC stage %v for %s", stage, entry)
	}
	t.Logf("compiling %s %s with dxc", entry, profile)
	run(t, "dxc", "shader.hlsl", []byte(source), "-T", profile, "-HV", "2018", "-E", entry, "-Fo", "compiled.dxil")
}

// DXIL passes the renderer's own bytecode directly to the Microsoft
// validator. Recompiling HLSL would bypass errors in the DXIL writer.
func DXIL(t *testing.T, entry string, minor uint8, blob []byte) {
	t.Helper()
	if os.Getenv("TROGON_DXC_DIR") == "" {
		return
	}
	t.Logf("validating %s SM 6.%d with dxv", entry, minor)
	run(t, "dxv", "shader.dxil", blob, "-o=validated.dxil")
}

func run(t *testing.T, tool, input string, data []byte, args ...string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		tool += ".exe"
	}
	bin, err := filepath.Abs(filepath.Join(os.Getenv("TROGON_DXC_DIR"), tool))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, input), data, 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), bin, append(args, input)...)
	cmd.Dir = dir
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s %v: %v\n%s", tool, args, err, output)
	}
}
