//go:build trogon_rayquery && !rust && !(js && wasm)

package window

import "github.com/gogpu/gputypes"

// The renderer adopts the window device, so enable queries when it is created.
const optionalRayQueries = gputypes.Features(gputypes.FeatureRayQuery)
