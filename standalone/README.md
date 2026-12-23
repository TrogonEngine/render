# Standalone renderer build

The renderer pins published Go revisions of core, GPU and platform.
With Go 1.27.1, build directly from the module manifest without a workspace.

```sh
GOWORK=off CGO_ENABLED=0 go build -mod=readonly ./...
```

## Offline checkout

Run `bash standalone/prepare.sh` once while the required modules are
available in your Go module cache or on the network. It creates a standard
Go vendor tree when one is absent. If the checkout already includes
`vendor/`, it compares the generated tree and preserves any local edits.
No patches to dependencies are required. A prepared checkout builds offline.

```sh
GOWORK=off GOPROXY=off CGO_ENABLED=0 go build -mod=vendor ./...
```
