package scenerender

import (
	"log/slog"
	"testing"
	"uuid"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/core/contracts/world"
	"github.com/trogonengine/render"
	"github.com/trogonengine/render/null"
	"github.com/trogonengine/render/testscene"
)

// played is a world in play in which nothing moved since the last tick.
type played struct{ *entities }

func (s played) Previous(e world.Entity) (world.GlobalTransform, bool) {
	return *s.all[e.Index()][world.GlobalTransformComponentID].(*world.GlobalTransform), true
}

func TestExtractCloth(t *testing.T) {
	d := null.New(null.Config{})
	defer d.Close()
	r, err := render.New(d, render.Config{ShadowSize: 64, ProbeSize: 16, DisableRayTracing: true})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	sheet := &gfx.MeshData{Label: "sheet"}
	for i := range 25 {
		sheet.Vertices = append(sheet.Vertices, float32(i%5)*.25, 0, float32(i/5)*.25, 0, 1, 0)
	}
	for i := range uint32(20) {
		if i%5 < 4 {
			sheet.Indices = append(sheet.Indices, i, i+5, i+6, i, i+6, i+1)
		}
	}
	reg, _, s := morphScene(t, testscene.MeshAsset(sheet))
	p := New(Config{Log: slog.New(slog.DiscardHandler)})
	p.reg, p.log, p.alpha, p.play = reg, p.cfg.Log, 1, true
	defer p.Shutdown(nil)
	out := &gfx.FramePacket{}
	draw := func(seconds float64) *gfx.FramePacket {
		out.Reset()
		p.skies.seconds = seconds
		p.draw(nil, r, played{s}, out)
		return out
	}
	mi := gfx.DefaultMeshInstance()
	mi.Mesh = uuid.UUID{15: 1}
	hung, loose, body := gfx.DefaultSceneCloth(), gfx.DefaultSceneCloth(), gfx.DefaultSceneClothCollider()
	hung.PinMin, hung.PinMax, hung.SelfCollision = mgl32.Vec3{-1, -1, -.1}, mgl32.Vec3{2, 1, .1}, true
	at := mgl32.Vec3{1000, 20, 5}
	pole := s.at(at, gfx.MeshInstanceComponentID, &mi)
	pole[gfx.SceneClothComponentID] = &hung
	s.at(mgl32.Vec3{0, 3, 0}, gfx.MeshInstanceComponentID, &mi)[gfx.SceneClothComponentID] = &loose
	s.at(mgl32.Vec3{0, 3, 0}, gfx.MeshInstanceComponentID, &mi)
	for i := range 40 {
		s.at(mgl32.Vec3{float32(i), 0, 0}, gfx.SceneClothColliderComponentID, &body)
	}
	for i := range 30 {
		draw(float64(i) / 60)
	}
	if len(out.Instances) != 3 || len(p.cloths.list) != 2 {
		t.Fatalf("%d instances and %d sheets", len(out.Instances), len(p.cloths.list))
	}
	flag := out.Instances[0]
	if c := p.cloths.list[flag.Entity]; !c.pinned || flag.Mesh != c.cloth.Mesh() || flag.MotionID == 0 {
		t.Errorf("the flag is drawn as %+v", flag)
	}
	if got := flag.Transform.Col(3).Vec3(); got != at {
		t.Errorf("the flag hangs at %v, want %v", got, at)
	}
	if c := p.cloths.list[out.Instances[1].Entity]; c.pinned || out.Instances[1].Mesh == out.Instances[2].Mesh {
		t.Error("the loose sheet is pinned, or drawn as the plain mesh")
	}
	if !p.moving {
		t.Error("the view would not be drawn again")
	}
	// The pins follow the entity. A new wind keeps the sheet, and another
	// weight makes a new one.
	kept := p.cloths.list[flag.Entity]
	pole[world.GlobalTransformComponentID].(*world.GlobalTransform).Position[0] += .5
	hung.Wind[0] = 3
	if got := draw(.55).Instances[0].Transform.Col(3)[0]; got != 1000.5 {
		t.Errorf("the flag hangs at x %v after its pole moved", got)
	}
	if p.cloths.list[flag.Entity] != kept {
		t.Error("the wind made a new sheet")
	}
	hung.Weight = .4
	draw(.6)
	if p.cloths.list[flag.Entity] == kept {
		t.Error("the sheet keeps its old weight")
	}
	delete(pole, gfx.SceneClothComponentID)
	if draw(.65); len(p.cloths.list) != 1 || out.Instances[0].Mesh != out.Instances[2].Mesh {
		t.Error("the sheet of an entity without cloth is still there")
	}
}
