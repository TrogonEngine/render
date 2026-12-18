package scenerender_test

import (
	"testing"
	"time"

	"github.com/trogonengine/assets"
	"github.com/trogonengine/core"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/core/contracts/world"
	worldplugin "github.com/trogonengine/core/world"
	"github.com/trogonengine/render"
	"github.com/trogonengine/render/null"
	"github.com/trogonengine/render/scenerender"
	"github.com/trogonengine/render/testscene"
)

func TestOnDemand(t *testing.T) {
	src := assets.NewMemSource()
	for _, mesh := range testscene.Assets() {
		if err := src.Put(mesh); err != nil {
			t.Fatal(err)
		}
	}
	scene := scenerender.New(scenerender.Config{OnDemand: true, Width: 320, Height: 180})
	app := core.NewApp(null.NewPlugin(null.Config{}), render.NewPlugin(render.Config{NoBackgroundPrewarm: true}), worldplugin.New(), assets.NewPlugin(assets.Config{Source: src}), scene)
	if err := app.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := app.Shutdown(); err != nil {
			t.Error(err)
		}
	}()
	w, err := app.CreateWorld(core.WorldConfig{Name: "edit:test", Mode: core.WorldEdit})
	if err != nil {
		t.Fatal(err)
	}
	store, _ := world.StoreOf(w)
	if err := testscene.Spawn(store); err != nil {
		t.Fatal(err)
	}
	for range 10 {
		if err := app.Frame(time.Second / 60); err != nil {
			t.Fatal(err)
		}
	}
	if scene.Extractions() != 0 || app.MustResource[gfx.Renderer]().Stats().Frames != 0 {
		t.Fatal("drew without a request")
	}
	var packet gfx.FramePacket
	pending, err := scene.ExtractWorld(w, &packet)
	if err != nil || pending+len(packet.Instances) == 0 {
		t.Fatal("explicit extraction failed", pending, err)
	}
}
