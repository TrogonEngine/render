package render

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/trogonengine/core/contracts/gfx"
)

func res(id uint64) gfx.Resource { return gfx.Resource{Kind: gfx.KindBuffer, ID: id} }

func TestDeletionQueueOrder(t *testing.T) {
	var q deletionQueue
	var freed []uint64
	release := func(r gfx.Resource) error { freed = append(freed, r.ID); return nil }

	q.deferAfter(res(1), 10, 0) // nothing submitted yet: free at the next collect
	q.deferOpen(res(2), 20)     // deferred inside frame 1
	q.deferOpen(res(3), 30)
	q.seal(1)
	q.deferAfter(res(4), 40, 1) // between frames 1 and 2
	q.deferOpen(res(5), 50)     // inside frame 2
	q.seal(2)
	if q.bytes != 150 {
		t.Fatalf("the queue holds %d bytes, want 150", q.bytes)
	}
	if idx, ok := q.oldest(); !ok || idx != 0 {
		t.Fatalf("oldest = %d, %t; want 0", idx, ok)
	}

	q.collect(0, release, nil)
	if !slices.Equal(freed, []uint64{1}) {
		t.Fatalf("collect(0) freed %v", freed)
	}
	q.collect(1, release, nil)
	if !slices.Equal(freed, []uint64{1, 2, 3, 4}) {
		t.Fatalf("collect(1) freed %v", freed)
	}
	if q.pending() != 1 || q.bytes != 50 {
		t.Fatalf("pending = %d holding %d bytes; want 1 holding 50", q.pending(), q.bytes)
	}
	q.collect(7, release, nil)
	if _, ok := q.oldest(); ok {
		t.Fatal("an empty queue has an oldest object")
	}
	if !slices.Equal(freed, []uint64{1, 2, 3, 4, 5}) || q.pending() != 0 || q.freed != 5 || q.bytes != 0 {
		t.Fatalf("freed %v, pending %d", freed, q.pending())
	}
}

func TestDeletionQueueFlushAndErrors(t *testing.T) {
	var q deletionQueue
	var freed []uint64
	q.deferAfter(res(1), 1, 9)
	q.deferOpen(res(2), 1)
	var bad []uint64
	q.flush(func(r gfx.Resource) error {
		freed = append(freed, r.ID)
		if r.ID == 2 {
			return errors.New("x")
		}
		return nil
	}, func(r gfx.Resource, err error) { bad = append(bad, r.ID) })
	if !slices.Equal(freed, []uint64{1, 2}) || !slices.Equal(bad, []uint64{2}) || q.pending() != 0 {
		t.Fatalf("freed %v, errors %v, pending %d", freed, bad, q.pending())
	}
}

func TestDeletionQueueCompacts(t *testing.T) {
	var q deletionQueue
	nop := func(gfx.Resource) error { return nil }
	for i := range 1000 {
		q.deferAfter(res(uint64(i)), 1, gfx.SubmissionIndex(i))
		q.collect(gfx.SubmissionIndex(i)-5, nop, nil)
	}
	if q.pending() > 10 || len(q.items) > 200 {
		t.Fatalf("queue grew: pending %d, len %d", q.pending(), len(q.items))
	}
}

func TestPreprocess(t *testing.T) {
	src := "a\n#ifdef X\nx\n#ifndef Y\nnoty\n#else\ny\n#endif\n#else\nnotx\n#endif\nz"
	def := func(set ...string) func(string) bool {
		return func(n string) bool { return slices.Contains(set, n) }
	}
	for _, tc := range []struct {
		defs []string
		want string
	}{
		{nil, "a\n\n\n\n\n\n\n\n\nnotx\n\nz"},
		{[]string{"X"}, "a\n\nx\n\nnoty\n\n\n\n\n\n\nz"},
		{[]string{"X", "Y"}, "a\n\nx\n\n\n\ny\n\n\n\n\nz"},
	} {
		got, err := preprocess(src, def(tc.defs...))
		if err != nil {
			t.Fatal(err)
		}
		if got != tc.want {
			t.Errorf("defs %v:\n got %q\nwant %q", tc.defs, got, tc.want)
		}
		if strings.Count(got, "\n") != strings.Count(src, "\n") {
			t.Errorf("defs %v: line count changed", tc.defs)
		}
	}
	for _, bad := range []string{"#ifdef X\n", "#endif\n", "#else\n", "#ifdef\n#endif", "#include x\n", "#ifdef X\n#else\n#else\n#endif"} {
		if _, err := preprocess(bad, def()); err == nil {
			t.Errorf("%q: no error", bad)
		}
	}
}

func TestVariantLabel(t *testing.T) {
	if variantLabel("lit", 0) != "lit" || variantLabel("lit", 5) != "lit+101" {
		t.Fatal(variantLabel("lit", 5))
	}
}
