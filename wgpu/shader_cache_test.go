//go:build !js

package wgpu

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/trogonengine/core/contracts/gfx"
)

func TestShaderDisk(t *testing.T) {
	root := t.TempDir()
	c := gfx.Caps{Backend: gfx.BackendVulkan, VendorID: 4, DeviceID: 7, Driver: "a", Adapter: "a"}
	path := shaderPath(root, c, 1, "compiler")
	for i := range 7 {
		other, format, compiler := c, gfx.TextureFormat(1), "compiler"
		switch i {
		case 0:
			other.VendorID++
		case 1:
			other.DeviceID++
		case 2:
			other.Driver += "b"
		case 3:
			other.Adapter += "b"
		case 4:
			other.Backend = gfx.BackendMetal
		case 5:
			format++
		case 6:
			compiler += "b"
		}
		if shaderPath(root, other, format, compiler) == path {
			t.Fatal("shared namespace", i)
		}
	}
	s := shaderDisk{dir: path}
	key := sha256.Sum256([]byte("first"))
	changed := sha256.Sum256([]byte("changed"))
	words := []uint32{0x07230203, 0x00010000, 0, 1, 0}
	s.save(key, words)
	if !slices.Equal(s.load(key), words) || s.load(changed) != nil {
		t.Fatal("source identity")
	}
	file := filepath.Join(path, fmt.Sprintf("%x.spv", key))
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, fmt.Sprintf("%x.spv", changed)), data, 0600); err != nil || s.load(changed) != nil {
		t.Fatal("swapped entries", err)
	}
	data[37] ^= 1
	for _, bad := range [][]byte{data, data[:16]} {
		if err := os.WriteFile(file, bad, 0600); err != nil || s.load(key) != nil {
			t.Fatal("damaged entry", err)
		}
	}
	s.save(key, words)
	if !slices.Equal(s.load(key), words) {
		t.Fatal("failed to recover")
	}
	t.Setenv("TROGON_SHADER_CACHE", "off")
	if shaderDirectory(c, 1) != "" {
		t.Fatal("disabled cache enabled")
	}
}

// Use a new process for each launch. Neither an in-memory pipeline
// nor a previously resident shader can account for a second-launch hit.
func TestVulkanShaderLaunch(t *testing.T) {
	if runtime.GOOS != "linux" || testBackend() != gfx.BackendVulkan {
		t.Skip("requires Linux Vulkan and an isolated XDG cache")
	}
	phase := os.Getenv("TROGON_TEST_SHADER_LAUNCH")
	if phase == "" {
		root := t.TempDir()
		for _, name := range []string{"cold", "warm", "repair"} {
			if name == "repair" {
				files, err := filepath.Glob(filepath.Join(root, "trogon", "shaders", "*", "*.spv"))
				if err != nil || len(files) != 2 {
					t.Fatal(files, err)
				}
				for _, f := range files {
					if err := os.WriteFile(f, []byte("incomplete"), 0600); err != nil {
						t.Fatal(err)
					}
				}
			}
			c := exec.Command(os.Args[0], "-test.run=^TestVulkanShaderLaunch$", "-test.v")
			c.Env = append(os.Environ(), "XDG_CACHE_HOME="+root, "TROGON_TEST_SHADER_LAUNCH="+name, "TROGON_SHADER_CACHE=on")
			out, err := c.CombinedOutput()
			t.Logf("%s\n%s", name, out)
			if err != nil {
				t.Fatal(err)
			}
			files, err := filepath.Glob(filepath.Join(root, "gogpu", "vulkan", "*", "pipeline.cache"))
			if err != nil || len(files) != 1 {
				t.Fatal("missing Vulkan cache", files, err)
			}
			if info, err := os.Stat(files[0]); err != nil || info.Size() < 32 {
				t.Fatal("invalid cache header", err)
			}
		}
		return
	}
	d := openTest(t)
	defer func() {
		if err := d.Close(); err != nil {
			t.Error(err)
		}
	}()
	for _, size := range []int{1, 2} {
		src := fmt.Sprintf("@compute @workgroup_size(%d) fn main() {}", size)
		sh, err := d.CreateBuiltinShader(&gfx.ShaderDesc{WGSL: src, Label: "launch"})
		if err != nil {
			t.Fatal(err)
		}
		pipe, err := d.CreateComputePipeline(&gfx.ComputePipelineDesc{Shader: sh, Entry: "main"})
		if err != nil {
			t.Fatal(err)
		}
		if err = d.Release(pipe.Resource()); err != nil {
			t.Fatal(err)
		}
		if err = d.Release(sh.Resource()); err != nil {
			t.Fatal(err)
		}
	}
	hits, misses := d.ShaderCacheStats()
	t.Logf("%s built-in shader hits %d, misses %d", phase, hits, misses)
	if hits+misses != 2 || (phase == "warm" && hits != 2) || (phase != "warm" && misses != 2) {
		t.Fatal("unexpected disk reuse")
	}
}
