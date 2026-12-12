package render

import (
	"errors"
	"slices"

	"github.com/trogonengine/core/contracts/gfx"
)

// passList keeps passes sorted by order; equal orders keep registration
// order.
type passList struct {
	entries []passEntry
	seq     int
}

type passEntry struct {
	order gfx.PassOrder
	seq   int
	pass  gfx.Pass
	own   bool // a TargetPass that opens its own render passes
}

func (l *passList) add(order gfx.PassOrder, p gfx.Pass) error {
	if p == nil {
		return errors.New("render: nil pass")
	}
	l.seq++
	tp, own := p.(gfx.TargetPass)
	l.entries = append(l.entries, passEntry{order, l.seq, p, own && tp.OwnTargets()})
	slices.SortStableFunc(l.entries, func(a, b passEntry) int {
		if a.order != b.order {
			return int(a.order - b.order)
		}
		return a.seq - b.seq
	})
	return nil
}

// Names returns the pass names in execution order.
func (l *passList) names() []string {
	out := make([]string, len(l.entries))
	for i, e := range l.entries {
		out[i] = e.pass.Name()
	}
	return out
}
