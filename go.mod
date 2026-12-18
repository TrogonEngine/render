module github.com/trogonengine/render

go 1.27

toolchain go1.27.1

require (
	github.com/go-gl/mathgl v1.2.0
	github.com/gogpu/gogpu v0.56.0
	github.com/gogpu/gpucontext v0.32.1
	github.com/gogpu/gputypes v0.9.2
	github.com/gogpu/wgpu v0.35.6
	github.com/trogonengine/core v0.1.0-alpha.1.0.20261218135702-00ed36e865f7
	github.com/trogonengine/gameui v0.1.0-alpha.1
	golang.org/x/sys v0.47.0
)

require (
	github.com/go-webgpu/goffi v0.6.8 // indirect
	github.com/go-webgpu/webgpu v0.6.0 // indirect
	github.com/gogpu/naga v0.22.8 // indirect
)

// Use the TrogonEngine forks at these versions so workspace checkouts still take precedence.
replace (
	github.com/go-webgpu/goffi v0.6.8 => github.com/trogonengine/goffi v0.6.9-0.20261213003626-41d17de267ef
	github.com/gogpu/gogpu v0.56.0 => github.com/trogonengine/platform v0.56.1-0.20261213105035-4047a9d0f698
	github.com/gogpu/naga v0.22.8 => github.com/trogonengine/shader v0.22.9-0.20261213003058-c7d3a4fd8451
	github.com/gogpu/wgpu v0.35.6 => github.com/trogonengine/gpu v0.0.0-20261213142409-55cd78ebe38a
)
