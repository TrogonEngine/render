// Package physical tells hardware adapters from software and virtual ones.
package physical

import "strings"

// Adapter filters out software and virtual devices from qualification.
// In particular a paravirtual Metal device may advertise itself as integrated.
func Adapter(kind, name string) bool {
	if kind != "integrated-gpu" && kind != "discrete-gpu" {
		return false
	}
	name = strings.ToLower(strings.TrimSpace(name))
	for _, marker := range []string{"paravirtual", "virtual gpu", "virtualbox", "vmware", "warp", "basic render", "llvmpipe", "lavapipe", "swiftshader"} {
		if strings.Contains(name, marker) {
			return false
		}
	}
	return name != ""
}
