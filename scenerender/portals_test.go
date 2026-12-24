package scenerender

import (
	"errors"
	"image"
	"log/slog"
	"testing"
	"time"
	"uuid"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/core/contracts/world"
	"github.com/trogonengine/render/testscene"
	"github.com/trogonengine/render/video"
)

// displays counts what a renderer holds for screens.
type displays struct {
	uploads
	textures  map[gfx.TextureID][2]uint32
	materials map[gfx.MaterialID]gfx.MaterialDesc
	next      uint64
	shown     []byte // the first byte of each frame written
}

func (d *displays) CreateViewTexture(_ string, w, h uint32) (gfx.TextureID, error) {
	d.next++
	d.textures[gfx.TextureID(d.next)] = [2]uint32{w, h}
	return gfx.TextureID(d.next), nil
}
func (d *displays) CreateMaterial(m *gfx.MaterialDesc) (gfx.MaterialID, error) {
	d.next++
	d.materials[gfx.MaterialID(d.next)] = *m
	return gfx.MaterialID(d.next), nil
}
func (d *displays) DestroyTexture(id gfx.TextureID) error   { delete(d.textures, id); return nil }
func (d *displays) DestroyMaterial(id gfx.MaterialID) error { delete(d.materials, id); return nil }

// portalScene is a plugin with a view, a renderer for screens and a store.
func portalScene(t *testing.T) (*Plugin, *displays, *entities) {
	t.Helper()
	data, _ := post()
	p := New(Config{Log: slog.New(slog.DiscardHandler)})
	d := &displays{textures: map[gfx.TextureID][2]uint32{}, materials: map[gfx.MaterialID]gfx.MaterialDesc{}}
	p.r, p.reg, p.log, p.alpha, p.viewRect = d, &meshes{mesh: testscene.MeshAsset(&data), rev: 1}, p.cfg.Log, 1, image.Rect(0, 0, 64, 36)
	s := &entities{types: world.NewTypes()}
	for _, c := range []world.ComponentType{world.Define[gfx.MeshInstance](gfx.MeshInstance{}), world.Define[gfx.CapsuleShadow](gfx.DefaultCapsuleShadow()), world.Define[gfx.SceneClipPlay](gfx.DefaultSceneClipPlay()), world.Define[gfx.SceneCloth](gfx.DefaultSceneCloth()), world.Define[gfx.SceneClothCollider](gfx.DefaultSceneClothCollider()), world.Define[gfx.SceneTracks](gfx.DefaultSceneTracks()), world.Define[gfx.SceneTrackSource](gfx.DefaultSceneTrackSource()), world.Define[gfx.SceneGrass](gfx.DefaultSceneGrass()), world.Define[gfx.SceneGrassPusher](gfx.DefaultSceneGrassPusher()), world.Define[gfx.SceneHairVolume](gfx.DefaultSceneHairVolume()), world.Define[gfx.ScenePortal](gfx.DefaultScenePortal()), world.Define[gfx.SceneScreen](gfx.DefaultSceneScreen()), world.Define[gfx.SceneVideo](gfx.DefaultSceneVideo()), world.Define[gfx.SceneVolume](gfx.DefaultSceneVolume()),
		world.Define[gfx.SceneLight](gfx.SceneLight{}), world.Define[gfx.Camera](gfx.Camera{}), world.Define[gfx.Sun](gfx.Sun{}), world.Define[gfx.SceneFog](gfx.SceneFog{}),
		world.Define[gfx.SceneDecal](gfx.SceneDecal{}), world.Define[gfx.SceneLens](gfx.SceneLens{}), world.Define[gfx.MorphWeights](gfx.MorphWeights{}), world.Define[gfx.SceneImpostor](gfx.SceneImpostor{}),
		world.Define[world.GlobalTransform](world.GlobalTransform{})} {
		if err := s.types.Add(c); err != nil {
			t.Fatal(err)
		}
	}
	return p, d, s
}

func TestPortalComponent(t *testing.T) {
	p, d, s := portalScene(t)
	mirror, door := gfx.DefaultScenePortal(), gfx.DefaultScenePortal()
	mirror.Roughness = .25
	door.Exit, door.Round = uuid.UUID{15: 2}, true
	s.at(mgl32.Vec3{1, 2, 3}, gfx.ScenePortalComponentID, &mirror)
	s.at(mgl32.Vec3{4, 5, 6}, gfx.ScenePortalComponentID, &door)
	s.at(mgl32.Vec3{7, 8, 9}, 0, nil)
	out := &gfx.FramePacket{}
	p.draw(nil, d, s, out)
	if len(out.Portals) != 2 || !p.snapshot.transient {
		t.Fatalf("%d portals, transient %t", len(out.Portals), p.snapshot.transient)
	}
	if q := out.Portals[0]; !q.Mirror() || q.Transform.Col(3) != (mgl32.Vec4{1, 2, 3, 1}) || q.Size != (mgl32.Vec2{1, 2}) || q.Roughness != .25 {
		t.Errorf("the mirror is %+v", q)
	}
	if q := out.Portals[1]; q.Mirror() || !q.Round || q.Exit.Col(3) != (mgl32.Vec4{7, 8, 9, 1}) {
		t.Errorf("the door is %+v", q)
	}
	door.Exit[15] = 99
	out.Reset()
	if p.draw(nil, d, s, out); len(out.Portals) != 1 {
		t.Error("a door to nowhere became a mirror")
	}
}

func TestScreenComponent(t *testing.T) {
	p, d, s := portalScene(t)
	mi, cam := gfx.DefaultMeshInstance(), gfx.DefaultCamera()
	mi.Mesh[15] = 1
	screen := gfx.DefaultSceneScreen()
	screen.Camera, screen.Brightness = uuid.UUID{15: 2}, 3
	s.at(mgl32.Vec3{0, 0, 0}, gfx.CameraComponentID, &cam)
	tv := s.at(mgl32.Vec3{0, 1, 0}, gfx.MeshInstanceComponentID, &mi)
	s.at(mgl32.Vec3{9, 0, 0}, gfx.CameraComponentID, &cam)
	out := &gfx.FramePacket{}
	draw := func() {
		out.Reset()
		p.draw(nil, d, s, out)
		p.extracted++
		p.sweepScreens()
	}
	if draw(); len(out.Views) != 1 || out.Instances[0].Material != 0 || len(d.textures) != 0 {
		t.Fatalf("%d views and %d textures without a screen", len(out.Views), len(d.textures))
	}
	tv[gfx.SceneScreenComponentID] = &screen
	draw()
	if len(out.Views) != 2 || len(d.textures) != 1 || len(d.materials) != 1 {
		t.Fatalf("a screen gives %d views, %d textures, %d materials", len(out.Views), len(d.textures), len(d.materials))
	}
	v, m := out.Views[1], d.materials[out.Instances[0].Material]
	if v.Target != gfx.TargetTexture || v.Width != 640 || v.Height != 360 || !v.WhenSeen || v.Interval != screen.Interval || d.textures[v.Texture] != [2]uint32{640, 360} {
		t.Errorf("the screen's view is %+v", v)
	}
	if eye := v.View.Inv().Col(3); !eye.ApproxEqual(mgl32.Vec4{9, 0, 0, 1}) {
		t.Errorf("the screen's camera is at %v", eye)
	}
	if m.Textures.Emissive != v.Texture || m.Params.Emissive[0] != 3 {
		t.Errorf("the screen's material is %+v", m)
	}
	screen.Width = 320
	if draw(); len(d.textures) != 1 || len(d.materials) != 1 || d.textures[out.Views[1].Texture] != [2]uint32{320, 360} {
		t.Errorf("a resized screen holds %v", d.textures)
	}
	delete(tv, gfx.SceneScreenComponentID)
	for range 4 {
		draw()
	}
	if len(d.textures) != 0 || len(d.materials) != 0 {
		t.Errorf("a screen that is gone holds %v", d.textures)
	}
}

func (d *displays) CreateDynamicTexture(_ string, w, h uint32) (gfx.TextureID, error) {
	return d.CreateViewTexture("", w, h)
}
func (d *displays) WriteDynamicTexture(id gfx.TextureID, rgba []byte) error {
	if size := d.textures[id]; len(rgba) != int(size[0]*size[1]*4) {
		return gfx.ErrInvalidHandle
	}
	d.shown = append(d.shown, rgba[0])
	return nil
}

// numbers is a film of ten frames a second whose pixels are the frame's
// number.
type numbers struct{ closed chan struct{} }

func (numbers) Size() (int, int)          { return 4, 2 }
func (numbers) Frames() int               { return 8 }
func (numbers) Start(i int) time.Duration { return time.Duration(i) * 100 * time.Millisecond }
func (n numbers) Close() error            { close(n.closed); return nil }
func (numbers) Decode(i int, dst *image.NRGBA) error {
	for k := range dst.Pix {
		dst.Pix[k] = byte(i)
	}
	return nil
}

func TestVideoComponent(t *testing.T) {
	p, d, s := portalScene(t)
	film := numbers{make(chan struct{})}
	name := uuid.UUID{9}
	p.cfg.Video = func(id uuid.UUID) (video.Decoder, error) {
		if id != name {
			return nil, errors.New("another film")
		}
		return film, nil
	}
	mi, v := gfx.DefaultMeshInstance(), gfx.DefaultSceneVideo()
	mi.Mesh[15], v.Video, v.Brightness = 1, name, 2
	tv := s.at(mgl32.Vec3{0, 1, 0}, gfx.MeshInstanceComponentID, &mi)
	tv[gfx.SceneVideoComponentID] = &v
	out := &gfx.FramePacket{}
	draw := func(step time.Duration) {
		out.Reset()
		if f := p.Film(uuid.UUID{}); f != nil {
			f.Advance(step) // the plugin's own clock needs an app
			f.Wait()
		}
		p.draw(nil, d, s, out)
		p.extracted++
		p.sweepFilms()
	}
	draw(0)
	draw(0)
	m := d.materials[out.Instances[0].Material]
	if len(d.shown) == 0 || d.shown[0] != 0 || m.Params.Emissive[0] != 2 || d.textures[m.Textures.Emissive] != [2]uint32{4, 2} {
		t.Fatalf("frames %v on material %+v", d.shown, m)
	}
	draw(250 * time.Millisecond)
	v.Start = .5
	draw(0)
	draw(0)
	if n := len(d.shown); n < 3 || d.shown[n-1] != 5 || d.shown[1] != 2 {
		t.Errorf("the film showed %v, want 0 2 5", d.shown)
	}
	v.Playing = false
	draw(0)
	draw(time.Second)
	if got := p.Film(uuid.UUID{}); got.Playing() || got.Time() != 500*time.Millisecond {
		t.Errorf("a paused film is at %v", got.Time())
	}
	// Another film that does not exist: the first closes, the mesh keeps
	// its own material.
	v.Video[3] = 1
	draw(0)
	select {
	case <-film.closed:
	case <-time.After(5 * time.Second):
		t.Error("the old film stays open")
	}
	if len(d.textures) != 0 || len(d.materials) != 0 || out.Instances[0].Material != 0 {
		t.Errorf("left %v and %v", d.textures, d.materials)
	}
}
