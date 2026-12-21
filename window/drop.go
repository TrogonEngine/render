package window

import "sync"

// maxDrops is how many drops wait for TakeFileDrops; older ones are lost.
const maxDrops = 64

// FileDrop is a set of files the user dragged from the OS onto the window,
// at X, Y in logical units, the units of pointer events.
type FileDrop struct {
	Paths []string
	X, Y  float32
}

// fileDrops keeps the drops and the drag in progress. gogpu calls the
// setters on the main thread; any goroutine may read.
type fileDrops struct {
	mu      sync.Mutex
	dropped []FileDrop
	drag    FileDrop
	over    bool
}

func (d *fileDrops) enter(paths []string, x, y float64) {
	d.mu.Lock()
	d.drag = FileDrop{Paths: append([]string(nil), paths...), X: float32(x), Y: float32(y)}
	d.over = true
	d.mu.Unlock()
}

func (d *fileDrops) move(x, y float64) {
	d.mu.Lock()
	if d.over {
		d.drag.X, d.drag.Y = float32(x), float32(y)
	}
	d.mu.Unlock()
}

func (d *fileDrops) leave() {
	d.mu.Lock()
	d.over, d.drag = false, FileDrop{}
	d.mu.Unlock()
}

func (d *fileDrops) drop(paths []string, x, y float64) {
	d.mu.Lock()
	d.over, d.drag = false, FileDrop{}
	if len(paths) > 0 {
		if len(d.dropped) == maxDrops {
			d.dropped = append(d.dropped[:0], d.dropped[1:]...)
		}
		d.dropped = append(d.dropped, FileDrop{Paths: append([]string(nil), paths...), X: float32(x), Y: float32(y)})
	}
	d.mu.Unlock()
}

func (d *fileDrops) take() []FileDrop {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.dropped) == 0 {
		return nil
	}
	out := d.dropped
	d.dropped = nil
	return out
}

func (d *fileDrops) dragging() (FileDrop, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.drag, d.over
}

// bindDrops routes gogpu's OS file drag events into p.drops.
func (p *Plugin) bindDrops() {
	p.gp.OnDragEnter(p.drops.enter)
	p.gp.OnDragMove(p.drops.move)
	p.gp.OnDragLeave(p.drops.leave)
	p.gp.OnDragDrop(p.drops.drop)
}

// TakeFileDrops returns the files dropped on the window since the last
// call, oldest first, or nil. At most 64 wait; older ones are lost. Any
// goroutine may call it.
func (p *Plugin) TakeFileDrops() []FileDrop { return p.drops.take() }

// FileDrag reports an OS file drag over the window that has not dropped or
// left yet, with its last position. Its Paths are empty where the platform
// reports them only on drop (Windows). Any goroutine may call it.
func (p *Plugin) FileDrag() (FileDrop, bool) { return p.drops.dragging() }
