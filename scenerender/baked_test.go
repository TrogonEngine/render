package scenerender

import (
	"testing"
	"uuid"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core"
	"github.com/trogonengine/core/contracts/gfx"
)

func TestExtractClips(t *testing.T) {
	m := face(t, nil, nil)
	m.Baked = &gfx.BakedMotion{Vertices: 3, Data: make([]uint32, 2*3*gfx.BakedWords), Clips: []gfx.BakedClip{{Name: "idle", Steps: 1, Rate: 1}, {Name: "walk", First: 1, Steps: 1, Rate: 1}}}
	_, draw, s := morphScene(t, m)
	mi := gfx.DefaultMeshInstance()
	mi.Mesh = uuid.UUID{15: 1}
	text := func(name string) core.Text {
		v, err := core.NewText(name)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	play := func(clip, next string, blend float32) *gfx.SceneClipPlay {
		c := gfx.DefaultSceneClipPlay()
		c.Clip, c.Next, c.Blend, c.Offset = text(clip), text(next), blend, .5
		return &c
	}
	for range 5 {
		s.at(mgl32.Vec3{}, gfx.MeshInstanceComponentID, &mi)
	}
	for i, c := range []*gfx.SceneClipPlay{nil, play("", "", 0), play("walk", "", 0), play("walk", "idle", .25), play("run", "", 0)} {
		if c != nil {
			s.all[i][gfx.SceneClipPlayComponentID] = c
		}
	}
	out := draw()
	want := []*gfx.ClipPlay{nil, {Start: .5, Speed: 1}, {Clip: 1, Start: .5, Speed: 1}, {Clip: 1, Start: .5, Speed: 1, Blend: .25, NextSpeed: 1}, nil}
	if len(out.Instances) != 2*len(want) {
		t.Fatalf("%d instances", len(out.Instances))
	}
	for i, w := range want {
		n := out.Instances[2*i].Play
		if n != out.Instances[2*i+1].Play {
			t.Errorf("entity %d: its parts play %d and %d", i, n, out.Instances[2*i+1].Play)
		}
		switch {
		case w == nil && n != 0:
			t.Errorf("entity %d plays %+v", i, out.Plays[n-1])
		case w != nil && (n == 0 || out.Plays[n-1] != *w):
			t.Errorf("entity %d has play %d of %+v, want %+v", i, n, out.Plays, *w)
		}
	}
}
