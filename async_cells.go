package render

import (
	"context"
	"errors"
	"sync"

	"github.com/trogonengine/core/contracts/gfx"
)

// CellDecoder reads or generates CPU data in the background. The handles
// refer to shared resources already owned by the caller. A decoder must
// honor cancellation, must not call the renderer and transfers ownership
// of its result. Decode may run concurrently on different keys.
type CellDecoder func(context.Context, WorldKey) ([]gfx.Instance, error)

type cellRead struct {
	done   chan struct{}
	cancel context.CancelFunc
	data   []gfx.Instance
	err    error
}

// AsyncCells is a bounded CellSource for one WorldStream. Acquire, Release
// and Close run on the render thread. A cancelled generation can never
// publish into a later request for the same cell.
type AsyncCells struct {
	decode  CellDecoder
	running chan struct{}
	pending map[WorldKey]*cellRead
	workers sync.WaitGroup
}

func NewAsyncCells(workers int, decode CellDecoder) (*AsyncCells, error) {
	if workers < 1 || workers > 256 || decode == nil {
		return nil, errors.New("render: invalid asynchronous cell source")
	}
	return &AsyncCells{decode: decode, running: make(chan struct{}, workers), pending: make(map[WorldKey]*cellRead)}, nil
}
func (a *AsyncCells) Acquire(k WorldKey) ([]gfx.Instance, bool, error) {
	if a.pending == nil {
		return nil, false, gfx.ErrClosed
	}
	if request := a.pending[k]; request != nil {
		select {
		case <-request.done:
			return request.data, request.err == nil, request.err
		default:
			return nil, false, nil
		}
	}
	select {
	case a.running <- struct{}{}:
	default:
		return nil, false, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	request := &cellRead{done: make(chan struct{}), cancel: cancel}
	a.pending[k] = request
	a.workers.Go(func() {
		defer func() { <-a.running; close(request.done) }()
		request.data, request.err = a.decode(ctx, k)
	})
	return nil, false, nil
}
func (a *AsyncCells) Release(k WorldKey) {
	if read := a.pending[k]; read != nil {
		read.cancel()
		delete(a.pending, k)
	}
}

// Close cancels and joins outstanding reads before the caller retires
// resources used by the decoder. Close the stream first.
func (a *AsyncCells) Close() {
	for k := range a.pending {
		a.Release(k)
	}
	a.pending = nil
	a.workers.Wait()
}
