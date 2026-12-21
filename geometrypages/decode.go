package geometrypages

import "github.com/trogonengine/core/contracts/gfx"

type decodedPage struct {
	index int
	mesh  *gfx.MeshData
	err   error
}

// One reader per stream bounds both concurrency and transient decode
// storage. The render thread alone owns the maps and creates GPU objects.
type decodeQueue struct {
	requests   chan int
	results    chan decodedPage
	stop, done chan struct{}
	active     map[int]bool
	ready      map[int]decodedPage
}

func newDecodeQueue(limit int, load func(int) (*gfx.MeshData, error)) *decodeQueue {
	q := &decodeQueue{requests: make(chan int, limit), results: make(chan decodedPage, limit), stop: make(chan struct{}), done: make(chan struct{}), active: make(map[int]bool), ready: make(map[int]decodedPage)}
	go func() {
		defer close(q.done)
		for {
			select {
			case <-q.stop:
				return
			case i := <-q.requests:
				select {
				case <-q.stop:
					return
				default:
				}
				m, err := load(i)
				q.results <- decodedPage{i, m, err}
			}
		}
	}()
	return q
}

func (q *decodeQueue) plan(s *Stream) {
	for len(q.results) > 0 {
		v := <-q.results
		q.ready[v.index] = v
	}
	for i := range q.ready {
		if s.nodes[i].used != s.frame {
			delete(q.ready, i)
			delete(q.active, i)
		}
	}
	for _, i := range s.want {
		if len(q.active) == cap(q.requests) {
			break
		}
		if s.nodes[i].mesh != 0 || s.upload != nil && i == s.loading || q.active[i] {
			continue
		}
		q.active[i] = true
		q.requests <- i
	}
}

func (q *decodeQueue) take(index int) (*gfx.MeshData, error) {
	v := q.ready[index]
	delete(q.ready, index)
	delete(q.active, index)
	return v.mesh, v.err
}

func (q *decodeQueue) close() {
	close(q.stop)
	<-q.done
}
