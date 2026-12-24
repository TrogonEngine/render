package main

import (
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render"
)

// crowd is a figure twice: with a skin, and with its motion baked.
type crowd struct {
	skinned, baked gfx.MeshID
	steps          *render.PoseClip
	tracks         []render.PoseTrack
	cloth          gfx.MaterialID
}

const (
	walkSteps, walkRate = 32, 30.
	walkSpeed           = 1.35 // metres a second, for a stride of .46
)

func (s *set) people() (err error) {
	c := &s.crowd
	m := figureMesh()
	sample := func(name string, steps int, rate float32, at func(phase float64) *posture) gfx.SkinClip {
		out := gfx.SkinClip{Name: name, Rate: rate, Loop: true, Joints: jointCount}
		for i := range steps {
			q := at(float64(i) / float64(steps)).matrices()
			out.Matrices = append(out.Matrices, q[:]...)
		}
		return out
	}
	clips := []gfx.SkinClip{
		sample("walk", walkSteps, walkRate, func(at float64) *posture { return walking(at, .46) }),
		sample("cheer", 20, walkRate, cheering),
		sample("stand", 30, 10, standing),
	}
	if c.skinned, err = s.r.CreateMesh(m); err != nil {
		return err
	}
	if c.steps, err = render.NewPoseClip(jointCount, clips[0].Matrices); err != nil {
		return err
	}
	baked, err := gfx.BakeSkin(m, clips)
	if err != nil {
		return err
	}
	c.baked, err = s.r.CreateMesh(baked)
	return err
}

// square is n people on a square. Without the feature they have a skin.
func square(n int) func(s *set, p *gfx.FramePacket, on bool) {
	side := int(math.Ceil(math.Sqrt(float64(n))))
	return func(s *set, p *gfx.FramePacket, on bool) {
		c := &s.crowd
		mixed := n > 6000
		s.eye, s.at, s.fov = vec{-5.4, 4.6, 9}, vec{4, -.6, -13}, .8
		daylight(p, 125, 38, 90)
		p.Environment.Fog = gfx.VolumetricFog{}
		p.Environment.Exposure = .72
		add(p, s.m.Cube, s.ground, vec{.30, .27, .24}, vec{0, -.52, -90}, vec{400, .5, 400})
		for i := range 48 * 56 { // slabs
			x, z := i%48, i/48
			tone := vec{.33, .30, .27}.Mul(.8 + .4*float32(hash(i, 20)))
			add(p, s.m.Cube, s.ground, tone, vec{float32(x-24)*3 + 1.5, -.1, 12 - float32(z)*3}, vec{1.485, .1, 1.485})
		}
		const pitch = 1.55
		if on {
			p.PlaySeconds = s.seconds
		}
		p.Tick = uint64(math.Round(s.seconds * 60))
		c.tracks = c.tracks[:0]
		for i := range n {
			row, col := i/side, i%side
			lane := col / 4 % 2 // four go, four come
			phase := float32(hash(i, 1))
			x := (float32(col)-float32(side)/2)*pitch + .5*float32(hash(i, 2)-.5)
			z := (float32(row)-6)*-pitch + .6*float32(hash(i, 3)-.5)
			yaw, speed := float32(0), float32(.9+.2*hash(i, 4))
			play := gfx.ClipPlay{Start: phase * walkSteps / walkRate, Speed: speed}
			still := mixed && col/4%5 == 2
			if still { // a group that watches
				play = gfx.ClipPlay{Clip: 2, Start: phase * 3, Speed: speed}
				if hash(i, 5) < .55 {
					play.Clip, play.Start = 1, phase
				} else if hash(i, 5) < .7 {
					play.Next, play.NextStart, play.NextSpeed, play.Blend = 1, phase, speed, .35 // half-hearted
				}
				yaw = 6.3 * float32(hash(i, 6))
			} else {
				if lane == 1 {
					yaw = math.Pi
				}
				way := float32(s.seconds) * walkSpeed * speed
				z += way * float32(math.Cos(float64(yaw)))
				yaw += .12 * float32(hash(i, 6)-.5)
			}
			size := float32(.93 + .14*hash(i, 7))
			tone := [...]vec{{.75, .18, .14}, {.2, .36, .62}, {.85, .66, .24}, {.86, .84, .8}, {.25, .45, .3}, {.5, .27, .5}, {.3, .3, .33}, {.8, .45, .25}}[int(hash(i, 8)*8)]
			in := gfx.Instance{Mesh: c.baked, Material: s.paint, Color: tone.Mul(.8).Add(vec{.16, .16, .16}).Vec4(1), MotionID: uint64(i + 1),
				Transform: mgl32.Translate3D(x, 0, z).Mul4(mgl32.HomogRotate3DY(yaw)).Mul4(mgl32.Scale3D(size, size, size))}
			if on {
				in.Play = p.AddPlay(play)
			} else {
				in.Mesh = c.skinned
				in.Palette, _ = p.AddPalette(jointCount)
				c.tracks = append(c.tracks, render.PoseTrack{Frame: phase * walkSteps, FramesPerTick: speed * walkRate / 60})
			}
			p.Instances = append(p.Instances, in)
		}
		if on {
			return
		}
		if err := s.r.SetPosePlayback(c.steps, c.tracks); err != nil {
			panic(err)
		}
	}
}
