// Unit tests of the framework-independent scheduling blocks: grouping, requirement merging, the first-fit
// resource scheduler and the worker loop.
package execution

import (
	"context"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestGroupBy(t *testing.T) {
	type test struct {
		name  string
		group string // empty means no group
	}
	key := func(x test) (string, bool) { return x.group, x.group != "" }

	tests := []struct {
		name  string
		input []test
		want  [][]string
	}{
		{name: "empty"},
		{
			name:  "no groups keeps every test on its own",
			input: []test{{"a", ""}, {"b", ""}},
			want:  [][]string{{"a"}, {"b"}},
		},
		{
			name:  "group sits at its first member and keeps selection order",
			input: []test{{"x", ""}, {"b2", "g"}, {"y", ""}, {"b1", "g"}, {"z", ""}},
			want:  [][]string{{"x"}, {"b2", "b1"}, {"y"}, {"z"}},
		},
		{
			name:  "interleaved groups",
			input: []test{{"a1", "a"}, {"b1", "b"}, {"a2", "a"}, {"b2", "b"}},
			want:  [][]string{{"a1", "a2"}, {"b1", "b2"}},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var got [][]string
			for _, g := range GroupBy(tc.input, key) {
				var names []string
				for _, m := range g {
					names = append(names, m.name)
				}
				got = append(got, names)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestMergeRequirements(t *testing.T) {
	tests := []struct {
		name    string
		members []Requirements
		want    Requirements
	}{
		{name: "none"},
		{
			name:    "single member is unchanged",
			members: []Requirements{{Conflicts: []string{"c"}, Taints: []string{"t"}, Tolerations: []string{"x"}, Pools: map[string]int{"p": 2}}},
			want:    Requirements{Conflicts: []string{"c"}, Taints: []string{"t"}, Tolerations: []string{"x"}, Pools: map[string]int{"p": 2}},
		},
		{
			name: "union of conflicts and taints, maximum pool demand",
			members: []Requirements{
				{Conflicts: []string{"a", "b"}, Taints: []string{"t1"}, Pools: map[string]int{"p": 1, "q": 5}},
				{Conflicts: []string{"b", "c"}, Taints: []string{"t2"}, Pools: map[string]int{"p": 3}},
			},
			want: Requirements{Conflicts: []string{"a", "b", "c"}, Taints: []string{"t1", "t2"}, Pools: map[string]int{"p": 3, "q": 5}},
		},
		{
			name: "intersection of tolerations",
			members: []Requirements{
				{Tolerations: []string{"a", "b"}},
				{Tolerations: []string{"b", "c"}},
			},
			want: Requirements{Tolerations: []string{"b"}},
		},
		{
			name: "a member without tolerations removes them all",
			members: []Requirements{
				{Tolerations: []string{"a"}},
				{},
			},
			want: Requirements{Tolerations: []string{}},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := MergeRequirements(tc.members)
			if len(got.Tolerations) == 0 && len(tc.want.Tolerations) == 0 {
				got.Tolerations, tc.want.Tolerations = nil, nil
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

func unit(name string, req Requirements, members ...string) *Unit[string] {
	if len(members) == 0 {
		members = []string{name}
	}
	return &Unit[string]{Name: name, Members: members, Requirements: req}
}

func TestResourceSchedulerValidation(t *testing.T) {
	tests := []struct {
		name    string
		units   []*Unit[string]
		pools   map[string]int
		wantErr bool
	}{
		{name: "ok", units: []*Unit[string]{unit("a", Requirements{Pools: map[string]int{"p": 1}})}, pools: map[string]int{"p": 1}},
		{name: "no pools configured ignores demands", units: []*Unit[string]{unit("a", Requirements{Pools: map[string]int{"p": 1}})}},
		{name: "unknown pool", units: []*Unit[string]{unit("a", Requirements{Pools: map[string]int{"x": 1}})}, pools: map[string]int{"p": 1}, wantErr: true},
		{name: "demand over capacity", units: []*Unit[string]{unit("a", Requirements{Pools: map[string]int{"p": 2}})}, pools: map[string]int{"p": 1}, wantErr: true},
		{name: "negative demand", units: []*Unit[string]{unit("a", Requirements{Pools: map[string]int{"p": -1}})}, pools: map[string]int{"p": 1}, wantErr: true},
		{name: "negative capacity", units: nil, pools: map[string]int{"p": -1}, wantErr: true},
		{name: "empty unit", units: []*Unit[string]{{Name: "a"}}, wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := NewResourceScheduler(tc.units, tc.pools)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tc.wantErr)
			}
		})
	}

	t.Run("same unit twice", func(t *testing.T) {
		u := unit("a", Requirements{})
		if _, err := NewResourceScheduler([]*Unit[string]{u, u}, nil); err == nil {
			t.Fatal("expected an error")
		}
	})
}

func next(t *testing.T, s Scheduler[string]) *Unit[string] {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	u, ok := s.Next(ctx)
	if !ok {
		t.Fatal("expected a unit")
	}
	return u
}

func TestResourceSchedulerFirstFit(t *testing.T) {
	a := unit("a", Requirements{Conflicts: []string{"c"}})
	b := unit("b", Requirements{Conflicts: []string{"c"}})
	c := unit("c", Requirements{})
	s, err := NewResourceScheduler([]*Unit[string]{a, b, c}, nil)
	if err != nil {
		t.Fatal(err)
	}

	if got := next(t, s); got != a {
		t.Fatalf("got %s, want a", got.Name)
	}
	// b conflicts with the running a, so first fit skips it.
	if got := next(t, s); got != c {
		t.Fatalf("got %s, want c", got.Name)
	}
	if snap := s.Snapshot(); snap.QueueLength != 1 || snap.QueueFront != "b" || snap.ActiveCount != 2 {
		t.Fatalf("unexpected snapshot %+v", snap)
	}

	s.Done(a)
	if got := next(t, s); got != b {
		t.Fatalf("got %s, want b", got.Name)
	}
	s.Done(b)
	s.Done(c)
	if snap := s.Snapshot(); snap.ActiveCount != 0 || snap.QueueLength != 0 {
		t.Fatalf("unexpected snapshot %+v", snap)
	}
}

func TestResourceSchedulerTaintsAndPools(t *testing.T) {
	tainter := unit("tainter", Requirements{Taints: []string{"disruptive"}})
	plain := unit("plain", Requirements{})
	tolerant := unit("tolerant", Requirements{Tolerations: []string{"disruptive"}})
	s, _ := NewResourceScheduler([]*Unit[string]{tainter, plain, tolerant}, nil)

	if got := next(t, s); got != tainter {
		t.Fatalf("got %s", got.Name)
	}
	if got := next(t, s); got != tolerant {
		t.Fatalf("got %s, want tolerant while plain waits", got.Name)
	}
	s.Done(tainter)
	if got := next(t, s); got != plain {
		t.Fatalf("got %s", got.Name)
	}

	big := unit("big", Requirements{Pools: map[string]int{"p": 2}})
	small := unit("small", Requirements{Pools: map[string]int{"p": 1}})
	ps, err := NewResourceScheduler([]*Unit[string]{big, small}, map[string]int{"p": 2})
	if err != nil {
		t.Fatal(err)
	}
	if got := next(t, ps); got != big {
		t.Fatalf("got %s", got.Name)
	}
	snap := ps.Snapshot()
	if snap.PoolAvailable["p"] != 0 || snap.QueueFront != "small" || snap.QueueFrontPools["p"] != 1 {
		t.Fatalf("unexpected snapshot %+v", snap)
	}
	ps.Done(big)
	if got := next(t, ps); got != small {
		t.Fatalf("got %s", got.Name)
	}
}

func TestResourceSchedulerReleasesDispatchTimeSnapshot(t *testing.T) {
	a := unit("a", Requirements{Conflicts: []string{"c"}})
	b := unit("b", Requirements{Conflicts: []string{"c"}})
	s, _ := NewResourceScheduler([]*Unit[string]{a, b}, nil)

	next(t, s)
	a.Requirements.Conflicts = nil // changed while running
	s.Done(a)
	if got := next(t, s); got != b {
		t.Fatalf("got %s, want b: the reservation taken at dispatch must be released", got.Name)
	}
}

func TestResourceSchedulerCancelUnblocksNext(t *testing.T) {
	a := unit("a", Requirements{Conflicts: []string{"c"}})
	b := unit("b", Requirements{Conflicts: []string{"c"}})
	s, _ := NewResourceScheduler([]*Unit[string]{a, b}, nil)
	next(t, s)

	ctx, cancel := context.WithCancel(context.Background())
	res := make(chan bool)
	go func() {
		_, ok := s.Next(ctx)
		res <- ok
	}()
	time.Sleep(50 * time.Millisecond)
	cancel()
	select {
	case ok := <-res:
		if ok {
			t.Fatal("expected no unit")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Next did not return after cancellation")
	}
}

func TestRun(t *testing.T) {
	var units []*Unit[string]
	for _, n := range []string{"a", "b", "c", "d", "e"} {
		units = append(units, unit(n, Requirements{}))
	}
	s, _ := NewResourceScheduler(units, nil)

	var mu sync.Mutex
	var ran []string
	var maxActive, active atomic.Int32
	Run(context.Background(), Scheduler[string](s), 2, func(_ context.Context, u *Unit[string]) {
		n := active.Add(1)
		for {
			m := maxActive.Load()
			if n <= m || maxActive.CompareAndSwap(m, n) {
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
		active.Add(-1)
		mu.Lock()
		ran = append(ran, u.Name)
		mu.Unlock()
	})

	if len(ran) != 5 {
		t.Fatalf("ran %v", ran)
	}
	if maxActive.Load() > 2 {
		t.Fatalf("more than 2 workers active: %d", maxActive.Load())
	}
	if snap := s.Snapshot(); snap.ActiveCount != 0 {
		t.Fatalf("units left active: %+v", snap)
	}
}

func TestRunReleasesUnitOnCancellation(t *testing.T) {
	// The unit is released even when the run is cancelled while it executes.
	a := unit("a", Requirements{})
	s, _ := NewResourceScheduler([]*Unit[string]{a}, nil)
	ctx, cancel := context.WithCancel(context.Background())
	Run(ctx, Scheduler[string](s), 1, func(context.Context, *Unit[string]) { cancel() })
	if snap := s.Snapshot(); snap.ActiveCount != 0 {
		t.Fatalf("unit not released: %+v", snap)
	}
}
