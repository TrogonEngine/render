package main

import (
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render"
)

var flareShots = []shot{
	look((*set).aside, render.PostProcess{}),
	look((*set).aside, render.PostProcess{Flare: gfx.Flare{Strength: 1}}),
	look((*set).evening, render.PostProcess{Flare: gfx.Flare{Strength: 1}}),
	// Six straight blades, and an anamorphic lens.
	func(s *set, p *gfx.FramePacket, on bool) {
		look((*set).aside, render.PostProcess{Flare: gfx.Flare{Strength: 1, Ghosts: 1, Burst: .5}})(s, p, on)
		s.optics.Iris = gfx.Iris{Blades: 6, Rotation: .3, Squeeze: .6, CatEye: .5}
	},
}

var halationShots = []shot{
	look((*set).evening, render.PostProcess{}),
	look((*set).evening, render.PostProcess{Halation: gfx.Halation{Strength: 1}}),
}

var localShots = []shot{
	look((*set).loft, render.PostProcess{}),
	look((*set).loft, render.PostProcess{LocalExposure: gfx.LocalExposure{Shadows: .55, Highlights: .55}}),
	look((*set).low, render.PostProcess{LocalExposure: gfx.LocalExposure{Shadows: .4, Highlights: .5}}),
	look((*set).loft, render.PostProcess{LocalExposure: gfx.LocalExposure{Shadows: .55, Highlights: .55, Detail: .5}}),
}
