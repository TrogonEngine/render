package video

import (
	"errors"
	"fmt"
	"time"

	"github.com/trogonengine/core/contracts/gfx"
)

// Screen copies what a Player shows to a texture. Use Texture as the
// emissive picture of a display, or as the base colour of a poster that
// moves. Call its methods on the thread that renders, between frames.
type Screen struct {
	Texture gfx.TextureID

	r      gfx.Renderer
	player *Player
	image  int
	size   int // of the light image
	shown  int
}

// lights is a renderer whose lights send out pictures.
type lights interface {
	UpdateLightImage(image, frame int, rgb []float32) error
	LightImageSize(image int) int
}

// NewScreen makes the texture for a player. It is black until the first
// frame. The renderer must have [gfx.DynamicTextures].
func NewScreen(r gfx.Renderer, label string, p *Player) (*Screen, error) {
	d, ok := r.(gfx.DynamicTextures)
	if !ok {
		return nil, fmt.Errorf("video: renderer without dynamic textures: %w", gfx.ErrUnsupported)
	}
	w, h := p.Size()
	id, err := d.CreateDynamicTexture(label, uint32(w), uint32(h))
	if err != nil {
		return nil, err
	}
	return &Screen{Texture: id, r: r, player: p, shown: -1}, nil
}

// Light also shows the film in one of the renderer's light images, counted
// from 1 as [gfx.Light.Image] is, so that a screen lights the room in its
// colours. 0 stops it, and leaves the picture that is there.
func (s *Screen) Light(image int) error {
	size := 0
	if image != 0 {
		l, ok := s.r.(lights)
		if !ok {
			return fmt.Errorf("video: renderer without light images: %w", gfx.ErrUnsupported)
		}
		if size = l.LightImageSize(image); size == 0 {
			return fmt.Errorf("video: no light image %d", image)
		}
	}
	s.image, s.size, s.shown = image, size, -1
	s.player.mu.Lock()
	s.player.light = size
	s.player.mu.Unlock()
	return nil
}

// Update moves the film by a step of the game's clock and uploads the
// frame if it is another one.
func (s *Screen) Update(dt time.Duration) error {
	s.player.Advance(dt)
	p := s.player.Picture()
	if p == nil || p.Index == s.shown {
		return nil
	}
	if err := s.r.(gfx.DynamicTextures).WriteDynamicTexture(s.Texture, p.Image.Pix); err != nil {
		return err
	}
	s.shown = p.Index
	if s.image > 0 {
		if len(p.light) != s.size*s.size*3 { // decoded before Light
			p.light = shrink(p.light, p.Image, s.size)
		}
		return s.r.(lights).UpdateLightImage(s.image, 0, p.light)
	}
	return nil
}

// Close frees the texture and closes the player.
func (s *Screen) Close() error {
	return errors.Join(s.r.DestroyTexture(s.Texture), s.player.Close())
}
