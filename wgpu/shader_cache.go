package wgpu

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime/debug"
	"sync/atomic"

	"github.com/trogonengine/core/contracts/gfx"
)

// shaderDisk only contains SPIR-V from the renderer's embedded programs.
// Pipeline objects and their format-specific variants are driver-owned.
type shaderDisk struct {
	dir          string
	hits, misses atomic.Uint64
}

const maxShaderBytes = 16 << 20

func shaderDirectory(c gfx.Caps, format gfx.TextureFormat) string {
	root, err := os.UserCacheDir()
	if err != nil || os.Getenv("TROGON_SHADER_CACHE") == "off" {
		return ""
	}
	build, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	for _, dep := range build.Deps {
		if dep.Path != "github.com/trogonengine/shader" {
			continue
		}
		if dep.Replace != nil {
			dep = dep.Replace
		}
		// An unversioned compiler checkout can change between runs.
		if dep.Version == "" || dep.Version == "(devel)" {
			return ""
		}
		return shaderPath(root, c, format, dep.Path+"@"+dep.Version+" "+dep.Sum)
	}
	return ""
}

func shaderPath(root string, c gfx.Caps, format gfx.TextureFormat, compiler string) string {
	// Keep compilation options here in sync with builtinshader.Compile.
	id := fmt.Sprintf("spirv-pointsize-vulkan-cross-bitcount %q %q %d %d %q %q %d", compiler, c.Backend, c.VendorID, c.DeviceID, c.Adapter, c.Driver, format)
	return filepath.Join(root, "trogon", "shaders", fmt.Sprintf("%x", sha256.Sum256([]byte(id))))
}

// A file holds the expanded source key, the generated words and a checksum
// of both. Treat stale, incomplete and oversized files as misses.
func (s *shaderDisk) load(key [32]byte) []uint32 {
	if s.dir == "" {
		return nil
	}
	f, err := os.Open(filepath.Join(s.dir, fmt.Sprintf("%x.spv", key)))
	if err != nil {
		return nil
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() < 84 || info.Size() > maxShaderBytes+64 || info.Size()%4 != 0 {
		return nil
	}
	b := make([]byte, int(info.Size()))
	if _, err = io.ReadFull(f, b); err != nil {
		return nil
	}
	body := b[:len(b)-32]
	if [32]byte(body) != key || sha256.Sum256(body) != [32]byte(b[len(body):]) || binary.LittleEndian.Uint32(body[32:]) != 0x07230203 {
		return nil
	}
	words := make([]uint32, (len(body)-32)/4)
	for i := range words {
		words[i] = binary.LittleEndian.Uint32(body[32+4*i:])
	}
	return words
}

func (s *shaderDisk) save(key [32]byte, words []uint32) {
	if s.dir == "" || len(words) < 5 || len(words) > maxShaderBytes/4 {
		return
	}
	if os.MkdirAll(s.dir, 0700) != nil {
		return
	}
	tmp, err := os.CreateTemp(s.dir, ".shader-*")
	if err != nil {
		return
	}
	defer os.Remove(tmp.Name())
	body := make([]byte, 32+4*len(words), 64+4*len(words))
	copy(body, key[:])
	for i, v := range words {
		binary.LittleEndian.PutUint32(body[32+4*i:], v)
	}
	digest := sha256.Sum256(body)
	_, err = tmp.Write(append(body, digest[:]...))
	if closeErr := tmp.Close(); err == nil && closeErr == nil {
		_ = os.Rename(tmp.Name(), filepath.Join(s.dir, fmt.Sprintf("%x.spv", key)))
	}
}

// ShaderCacheStats counts built-in module loads and compilation misses
// for this device. A disabled disk cache contributes neither.
func (d *Device) ShaderCacheStats() (hits, misses uint64) {
	return d.shadersDisk.hits.Load(), d.shadersDisk.misses.Load()
}
