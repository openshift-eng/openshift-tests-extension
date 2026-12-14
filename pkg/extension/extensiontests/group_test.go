// Unit tests of group execution in extensiontests, without child processes: the controller role (Run plans
// units and dispatches a group through spawnGroup, replaced by spawnRecorder), the child role (RunGroup
// calls the group runner, replaced by groupFixture), and DecodeGroupResults. test/acceptance runs the same
// paths with a real binary.
package extensiontests

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/openshift-eng/openshift-tests-extension/pkg/dbtime"
)

type recordingWriter struct {
	mu    sync.Mutex
	names []string
}

func (w *recordingWriter) Write(r *ExtensionTestResult) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.names = append(w.names, r.Name)
}
func (w *recordingWriter) Flush() error { return nil }

// groupFixture builds specs and a group that records how it was run.
type groupFixture struct {
	mu        sync.Mutex
	runGroups [][]string                                  // member names of each in-process group run
	runs      []string                                    // names run through the ordinary in-process path
	respond   func(names []string) []*ExtensionTestResult // results index-aligned with names
}

func (f *groupFixture) group(id string) *Group {
	return NewGroup(id, "group "+id, "test", f.runGroup)
}

func (f *groupFixture) member(g *Group, name string) *ExtensionTestSpec {
	return &ExtensionTestSpec{
		Name:      name,
		Lifecycle: LifecycleBlocking,
		Group:     g,
		Run:       f.run(name),
	}
}

func (f *groupFixture) plain(name string) *ExtensionTestSpec {
	return &ExtensionTestSpec{Name: name, Lifecycle: LifecycleBlocking, Run: f.run(name)}
}

func (f *groupFixture) run(name string) func(context.Context) *ExtensionTestResult {
	return func(context.Context) *ExtensionTestResult {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.runs = append(f.runs, name)
		return &ExtensionTestResult{Name: name, Result: ResultPassed}
	}
}

func informingMember(spec *ExtensionTestSpec) *ExtensionTestSpec {
	spec.Lifecycle = LifecycleInforming
	return spec
}

func passAll(names []string) []*ExtensionTestResult {
	var out []*ExtensionTestResult
	for _, n := range names {
		out = append(out, &ExtensionTestResult{Name: n, Result: ResultPassed})
	}
	return out
}

func (f *groupFixture) runGroup(_ context.Context, members ExtensionTestSpecs) []*ExtensionTestResult {
	f.mu.Lock()
	defer f.mu.Unlock()
	names := members.Names()
	f.runGroups = append(f.runGroups, names)
	if f.respond != nil {
		return f.respond(names)
	}
	return passAll(names)
}

func TestRunGroup(t *testing.T) {
	ctx := context.Background()

	t.Run("all members run with a single runner call", func(t *testing.T) {
		f := &groupFixture{}
		g := f.group("1")
		w := &recordingWriter{}
		results, err := ExtensionTestSpecs{f.member(g, "a1"), f.member(g, "a2"), f.member(g, "a3")}.RunGroup(ctx, w)
		require.NoError(t, err)
		assert.Equal(t, [][]string{{"a1", "a2", "a3"}}, f.runGroups)
		assert.Empty(t, f.runs)
		assert.Equal(t, []string{"a1", "a2", "a3"}, w.names)
		for _, r := range results {
			assert.Equal(t, LifecycleBlocking, r.Lifecycle)
			assert.NotNil(t, r.StartTime)
			assert.NotNil(t, r.EndTime)
		}
	})

	t.Run("a missing result fails the member and keeps its lifecycle", func(t *testing.T) {
		f := &groupFixture{respond: func([]string) []*ExtensionTestResult {
			return []*ExtensionTestResult{{Name: "a1", Result: ResultPassed}, nil}
		}}
		g := f.group("1")
		specs := ExtensionTestSpecs{f.member(g, "a1"), f.member(g, "a2")}
		for _, spec := range specs {
			spec.Lifecycle = LifecycleInforming
		}
		results, err := specs.RunGroup(ctx, &recordingWriter{})
		assert.NoError(t, err, "an informing failure is not terminal")
		require.Len(t, results, 2)
		assert.Equal(t, ResultPassed, results[0].Result)
		assert.Equal(t, ResultFailed, results[1].Result)
		assert.Equal(t, LifecycleInforming, results[1].Lifecycle)
		assert.Contains(t, results[1].Error, "no result")
	})

	t.Run("a short result slice fails the members without a result", func(t *testing.T) {
		f := &groupFixture{respond: func(names []string) []*ExtensionTestResult { return passAll(names[:1]) }}
		g := f.group("1")
		results, err := ExtensionTestSpecs{f.member(g, "a1"), f.member(g, "a2")}.RunGroup(ctx, &recordingWriter{})
		assert.EqualError(t, err, "1 tests failed")
		require.Len(t, results, 2)
		assert.Equal(t, "a2", results[1].Name)
	})

	t.Run("AfterEach sees the member name, also for a missing result", func(t *testing.T) {
		f := &groupFixture{respond: func([]string) []*ExtensionTestResult { return nil }}
		g := f.group("1")
		specs := ExtensionTestSpecs{f.member(g, "a1"), f.member(g, "a2")}
		var after []string
		specs.AddAfterEach(func(r *ExtensionTestResult) { after = append(after, r.Name) })
		_, err := specs.RunGroup(ctx, &recordingWriter{})
		assert.EqualError(t, err, "2 tests failed")
		assert.Equal(t, []string{"a1", "a2"}, after)
	})

	t.Run("unknown result types are normalized to failed", func(t *testing.T) {
		f := &groupFixture{respond: func(names []string) []*ExtensionTestResult {
			return []*ExtensionTestResult{{Name: names[0], Result: ""}, {Name: names[1], Result: ResultSkipped}}
		}}
		g := f.group("1")
		results, err := ExtensionTestSpecs{f.member(g, "a1"), f.member(g, "a2")}.RunGroup(ctx, &recordingWriter{})
		assert.Error(t, err)
		assert.Equal(t, ResultFailed, results[0].Result)
		assert.Equal(t, ResultSkipped, results[1].Result)
	})

	t.Run("each member's duration comes from its own timestamps", func(t *testing.T) {
		base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		f := &groupFixture{respond: func(names []string) []*ExtensionTestResult {
			return []*ExtensionTestResult{
				{Name: names[0], Result: ResultPassed, StartTime: dbtime.Ptr(base), EndTime: dbtime.Ptr(base.Add(2 * time.Second))},
				{Name: names[1], Result: ResultPassed, StartTime: dbtime.Ptr(base), EndTime: dbtime.Ptr(base.Add(time.Hour)), Duration: 7},
			}
		}}
		g := f.group("1")
		results, err := ExtensionTestSpecs{f.member(g, "a1"), f.member(g, "a2")}.RunGroup(ctx, &recordingWriter{})
		require.NoError(t, err)
		assert.Equal(t, int64(2000), results[0].Duration)
		assert.Equal(t, int64(7), results[1].Duration, "an explicit duration is preserved")
	})

	t.Run("hooks bracket the group run, BeforeAll and AfterAll run once, BeforeSpawn never", func(t *testing.T) {
		f := &groupFixture{}
		var events []string
		f.respond = func(names []string) []*ExtensionTestResult {
			events = append(events, "run")
			return passAll(names)
		}
		g := f.group("1")
		specs := ExtensionTestSpecs{f.member(g, "a1"), f.member(g, "a2")}
		specs.AddBeforeAll(func() { events = append(events, "beforeAll") })
		specs.AddAfterAll(func() { events = append(events, "afterAll") })
		specs.AddBeforeSpawn(func(string, *SpawnOptions) { events = append(events, "spawn") })
		specs.AddBeforeEach(func(s ExtensionTestSpec) { events = append(events, "before "+s.Name) })
		specs.AddAfterEach(func(r *ExtensionTestResult) { events = append(events, "after "+r.Name) })

		_, err := specs.RunGroup(ctx, &recordingWriter{})
		require.NoError(t, err)
		assert.Equal(t, []string{"beforeAll", "before a1", "before a2", "run", "after a1", "after a2", "afterAll"}, events)
	})

	t.Run("a cancelled context starts nothing, but AfterAll still runs", func(t *testing.T) {
		f := &groupFixture{}
		g := f.group("1")
		specs := ExtensionTestSpecs{f.member(g, "a1"), f.member(g, "a2")}
		afterAll, beforeEach := 0, 0
		specs.AddAfterAll(func() { afterAll++ })
		specs.AddBeforeEach(func(ExtensionTestSpec) { beforeEach++ })

		cancelled, cancel := context.WithCancel(ctx)
		cancel()
		results, err := specs.RunGroup(cancelled, &recordingWriter{})
		require.NoError(t, err)
		assert.Empty(t, results)
		assert.Empty(t, f.runGroups)
		assert.Zero(t, beforeEach)
		assert.Equal(t, 1, afterAll)
	})
}

func TestRequireGroup(t *testing.T) {
	f := &groupFixture{}
	g1, g2 := f.group("1"), f.group("2")
	a1 := f.member(g1, "a1")

	tests := []struct {
		name    string
		specs   ExtensionTestSpecs
		wantErr string
	}{
		{name: "two members of one runnable group", specs: ExtensionTestSpecs{a1, f.member(g1, "a2")}},
		{name: "a single member", specs: ExtensionTestSpecs{a1}, wantErr: "at least two"},
		{name: "no specs", wantErr: "at least two"},
		{name: "a nil spec", specs: ExtensionTestSpecs{a1, nil}, wantErr: "must not be nil"},
		{name: "the same spec twice", specs: ExtensionTestSpecs{a1, a1}, wantErr: "same spec pointer"},
		{name: "a spec without a group", specs: ExtensionTestSpecs{f.plain("p"), a1}, wantErr: "not a member of a group"},
		{name: "different groups", specs: ExtensionTestSpecs{a1, f.member(g2, "b1")}, wantErr: "not members of the same group"},
		{name: "mixed lifecycles", specs: ExtensionTestSpecs{a1, informingMember(f.member(g1, "a3"))}, wantErr: "mixes lifecycles"},
		{
			name:    "a group that came from JSON has no runner",
			specs:   ExtensionTestSpecs{f.member(&Group{ID: "3", Name: "g3"}, "c1"), f.member(&Group{ID: "3", Name: "g3"}, "c2")},
			wantErr: "not members of the same group",
		},
	}
	shared := &Group{ID: "3", Name: "g3"}
	tests = append(tests, struct {
		name    string
		specs   ExtensionTestSpecs
		wantErr string
	}{name: "a shared group without a runner", specs: ExtensionTestSpecs{f.member(shared, "c1"), f.member(shared, "c2")}, wantErr: "no runner"})

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			group, err := tt.specs.RequireGroup()
			if tt.wantErr != "" {
				assert.ErrorContains(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Same(t, g1, group)
		})
	}

	t.Run("RunGroup validates before BeforeAll", func(t *testing.T) {
		specs := ExtensionTestSpecs{a1, a1}
		called := 0
		specs.AddBeforeAll(func() { called++ })
		_, err := specs.RunGroup(context.Background(), &recordingWriter{})
		assert.Error(t, err)
		assert.Zero(t, called)
	})
}

// spawnRecorder replaces the group child process.
type spawnRecorder struct {
	mu       sync.Mutex
	calls    []spawnCall
	respond  func(names []string) []*ExtensionTestResult
	released chan struct{} // when set, a spawn blocks until it is closed
}

type spawnCall struct {
	names   []string
	timeout time.Duration
	env     map[string]string
}

func (s *spawnRecorder) callCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.calls)
}

func (f *groupFixture) ran() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.runs...)
}

func (s *spawnRecorder) install(t *testing.T) {
	old := spawnGroup
	spawnGroup = func(ctx context.Context, members ExtensionTestSpecs, timeout time.Duration, env map[string]string) []*ExtensionTestResult {
		names := members.Names()
		s.mu.Lock()
		s.calls = append(s.calls, spawnCall{names: names, timeout: timeout, env: env})
		s.mu.Unlock()
		if s.released != nil {
			<-s.released
		}
		if s.respond != nil {
			return s.respond(names)
		}
		return passAll(names)
	}
	t.Cleanup(func() { spawnGroup = old })
}

func TestRunDispatchesGroupsToOneChild(t *testing.T) {
	ctx := context.Background()

	t.Run("a selection of one group spawns it, instead of running members locally", func(t *testing.T) {
		f := &groupFixture{}
		sp := &spawnRecorder{}
		sp.install(t)
		g := f.group("1")
		w := &recordingWriter{}
		results, err := ExtensionTestSpecs{f.member(g, "a1"), f.member(g, "a2")}.Run(ctx, w, 4)
		require.NoError(t, err)
		require.Len(t, sp.calls, 1)
		assert.Equal(t, []string{"a1", "a2"}, sp.calls[0].names)
		assert.Equal(t, 2*DefaultSpawnTimeout, sp.calls[0].timeout)
		assert.Empty(t, f.runs)
		assert.Empty(t, f.runGroups)
		assert.Len(t, results, 2)
		assert.ElementsMatch(t, []string{"a1", "a2"}, w.names)
	})

	t.Run("a group plus a singleton: one child for the group, the singleton runs as before", func(t *testing.T) {
		f := &groupFixture{}
		sp := &spawnRecorder{}
		sp.install(t)
		g := f.group("1")
		singleton := f.plain("p")
		parallelRan := false
		singleton.RunParallel = func(context.Context) *ExtensionTestResult {
			parallelRan = true
			return &ExtensionTestResult{Name: "p", Result: ResultPassed}
		}
		results, err := ExtensionTestSpecs{f.member(g, "a1"), singleton, f.member(g, "a2")}.Run(ctx, &recordingWriter{}, 4)
		require.NoError(t, err)
		require.Len(t, sp.calls, 1)
		assert.Equal(t, []string{"a1", "a2"}, sp.calls[0].names, "members keep their selection order")
		assert.True(t, parallelRan)
		assert.Len(t, results, 3)
	})

	t.Run("a single selected member of a group is an ordinary test", func(t *testing.T) {
		f := &groupFixture{}
		sp := &spawnRecorder{}
		sp.install(t)
		g := f.group("1")
		_, err := ExtensionTestSpecs{f.member(g, "a1"), f.plain("p")}.Run(ctx, &recordingWriter{}, 4)
		require.NoError(t, err)
		assert.Empty(t, sp.calls)
		assert.ElementsMatch(t, []string{"a1", "p"}, f.runs)
	})

	t.Run("a nil RunParallel falls back to Run for singletons only", func(t *testing.T) {
		f := &groupFixture{}
		sp := &spawnRecorder{}
		sp.install(t)
		g := f.group("1")
		_, err := ExtensionTestSpecs{f.member(g, "a1"), f.member(g, "a2"), f.plain("p")}.Run(ctx, &recordingWriter{}, 4)
		require.NoError(t, err)
		assert.Equal(t, []string{"p"}, f.runs)
		assert.Len(t, sp.calls, 1)
	})

	t.Run("results come back per member, in request order, under the registered names", func(t *testing.T) {
		f := &groupFixture{}
		sp := &spawnRecorder{respond: func(names []string) []*ExtensionTestResult {
			return []*ExtensionTestResult{
				{Name: "child-a1", Result: ResultPassed},
				{Name: names[1], Result: ResultFailed, Error: "boom"},
				nil,
			}
		}}
		sp.install(t)
		g := f.group("1")
		specs := ExtensionTestSpecs{f.member(g, "a1"), f.member(g, "a2"), f.member(g, "a3")}
		w := &recordingWriter{}
		results, err := specs.Run(ctx, w, 4)
		assert.EqualError(t, err, "2 tests failed")
		require.Len(t, results, 3)
		assert.Equal(t, []string{"a1", "a2", "a3"}, w.names)
		assert.Equal(t, ResultPassed, results[0].Result)
		assert.Equal(t, "boom", results[1].Error)
		assert.Contains(t, results[2].Error, "no result")
	})

	t.Run("hook order: BeforeAll, BeforeSpawn and BeforeEach per member, spawn, AfterEach, AfterAll", func(t *testing.T) {
		f := &groupFixture{}
		var mu sync.Mutex
		var events []string
		add := func(e string) { mu.Lock(); events = append(events, e); mu.Unlock() }
		sp := &spawnRecorder{respond: func(names []string) []*ExtensionTestResult {
			add("spawn")
			return passAll(names)
		}}
		sp.install(t)
		g := f.group("1")
		specs := ExtensionTestSpecs{f.member(g, "a1"), f.member(g, "a2")}
		specs.AddBeforeAll(func() { add("beforeAll") })
		specs.AddAfterAll(func() { add("afterAll") })
		specs.AddBeforeSpawn(func(name string, _ *SpawnOptions) { add("beforeSpawn " + name) })
		specs.AddBeforeEach(func(s ExtensionTestSpec) { add("beforeEach " + s.Name) })
		specs.AddAfterEach(func(r *ExtensionTestResult) { add("afterEach " + r.Name) })

		_, err := specs.Run(ctx, &recordingWriter{}, 1)
		require.NoError(t, err)
		assert.Equal(t, []string{
			"beforeAll", "beforeSpawn a1", "beforeSpawn a2", "beforeEach a1", "beforeEach a2",
			"spawn", "afterEach a1", "afterEach a2", "afterAll",
		}, events)
	})

	t.Run("spawn hooks do not run in a marked child", func(t *testing.T) {
		t.Setenv(SpawnedChildEnv, "1")
		f := &groupFixture{}
		(&spawnRecorder{}).install(t)
		g := f.group("1")
		specs := ExtensionTestSpecs{f.member(g, "a1"), f.member(g, "a2")}
		called := 0
		specs.AddBeforeSpawn(func(string, *SpawnOptions) { called++ })
		_, err := specs.Run(ctx, &recordingWriter{}, 1)
		require.NoError(t, err)
		assert.Zero(t, called)
	})

	t.Run("spawn hook overrides feed the merged environment and the summed timeout", func(t *testing.T) {
		f := &groupFixture{}
		sp := &spawnRecorder{}
		sp.install(t)
		g := f.group("1")
		a1, a2, a3 := f.member(g, "a1"), f.member(g, "a2"), f.member(g, "a3")
		a1.Timeout = 10 * time.Minute
		a2.Timeout = 20 * time.Minute // a3 has none: the 90 minute default applies
		specs := ExtensionTestSpecs{a1, a2, a3}
		specs.AddBeforeSpawn(func(name string, o *SpawnOptions) {
			if name == "a2" {
				o.Timeout = 30 * time.Minute // overrides the member's own value
			}
			if o.Env == nil {
				o.Env = map[string]string{}
			}
			o.Env["COMMON"] = "x"
			o.Env["ONLY_"+name] = "1"
		})
		_, err := specs.Run(ctx, &recordingWriter{}, 1)
		require.NoError(t, err)
		require.Len(t, sp.calls, 1)
		assert.Equal(t, 10*time.Minute+30*time.Minute+DefaultSpawnTimeout, sp.calls[0].timeout)
		assert.Equal(t, map[string]string{"COMMON": "x", "ONLY_a1": "1", "ONLY_a2": "1", "ONLY_a3": "1"}, sp.calls[0].env)
	})

	t.Run("conflicting environment values fail every member without spawning", func(t *testing.T) {
		f := &groupFixture{}
		sp := &spawnRecorder{}
		sp.install(t)
		g := f.group("1")
		specs := ExtensionTestSpecs{f.member(g, "a1"), f.member(g, "a2"), f.member(g, "a3")}
		specs.AddBeforeSpawn(func(name string, o *SpawnOptions) {
			o.Env = map[string]string{"SLOT": name}
		})
		results, err := specs.Run(ctx, &recordingWriter{}, 1)
		assert.EqualError(t, err, "3 tests failed")
		assert.Empty(t, sp.calls)
		require.Len(t, results, 3)
		for _, r := range results {
			assert.Contains(t, r.Error, `"SLOT" (set by: a1, a2, a3)`)
		}
	})

	// The exit status of a group child must agree with the records its parent decodes, so failures are
	// counted on the result after the AfterEach hooks, exactly as it is published.
	for _, tc := range []struct {
		name      string
		runner    Result
		afterEach Result
		wantErr   string
	}{
		{name: "AfterEach turning a pass into a failure counts the failure", runner: ResultPassed, afterEach: ResultFailed, wantErr: "1 tests failed"},
		{name: "AfterEach turning a failure into a pass counts no failure", runner: ResultFailed, afterEach: ResultPassed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &groupFixture{}
			sp := &spawnRecorder{respond: func(names []string) []*ExtensionTestResult {
				return []*ExtensionTestResult{{Name: names[0], Result: tc.runner}, {Name: names[1], Result: ResultPassed}}
			}}
			sp.install(t)
			g := f.group("1")
			first := f.member(g, "a1")
			specs := ExtensionTestSpecs{first, f.member(g, "a2")}
			specs.AddAfterEach(func(r *ExtensionTestResult) {
				if r.Name == first.Name {
					r.Result = tc.afterEach
				}
			})
			results, err := specs.Run(ctx, &recordingWriter{}, 1)
			if tc.wantErr == "" {
				assert.NoError(t, err)
			} else {
				assert.EqualError(t, err, tc.wantErr)
			}
			assert.Equal(t, tc.afterEach, results[0].Result)
		})
	}
}

func TestRunGroupUnitHoldsOneReservation(t *testing.T) {
	f := &groupFixture{}
	g := f.group("1")
	a1, a2 := f.member(g, "a1"), f.member(g, "a2")
	a1.Resources.Isolation.Conflict = []string{"x"}
	a2.Resources.Isolation.Conflict = []string{"y"}
	other := f.plain("other")
	other.Resources.Isolation.Conflict = []string{"y"} // conflicts with a member, so with the whole unit
	free := f.plain("free")

	release := make(chan struct{})
	sp := &spawnRecorder{released: release}
	sp.install(t)

	var sched Scheduler
	var started sync.WaitGroup
	started.Add(1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = ExtensionTestSpecs{a1, a2, other, free}.Run(context.Background(), &recordingWriter{}, 2,
			WithSchedulerAccessor(func(s Scheduler) { sched = s; started.Done() }))
	}()
	started.Wait()

	require.Eventually(t, func() bool {
		snap := sched.(SchedulerDiagnostics).GetSnapshot()
		// The group is running (1 active unit); "free" was picked by the second worker and finished or is
		// running; "other" waits for the group's conflict.
		return sp.callCount() == 1 && snap.QueueLength == 1 && snap.QueueFront == "other"
	}, 2*time.Second, 5*time.Millisecond)
	require.Eventually(t, func() bool { return len(f.ran()) == 1 }, 2*time.Second, 5*time.Millisecond)
	assert.Equal(t, []string{"free"}, f.ran())

	close(release)
	<-done
	assert.ElementsMatch(t, []string{"free", "other"}, f.runs)
}

func TestSchedulerUnitsForGroups(t *testing.T) {
	f := &groupFixture{}
	g := f.group("1")
	a1, a2 := f.member(g, "a1"), f.member(g, "a2")
	a1.Resources.ResourcePools = map[string]int{"p": 1}
	a2.Resources.ResourcePools = map[string]int{"p": 3}
	a1.Resources.Isolation.Toleration = []string{"t", "u"}
	a2.Resources.Isolation.Toleration = []string{"t"}

	ts, err := newScheduler(ExtensionTestSpecs{a1, f.plain("p"), a2}, true, WithResourcePoolCapacity(map[string]int{"p": 3}))
	require.NoError(t, err)

	units := planUnits(ExtensionTestSpecs{a1, f.plain("p"), a2}, true)
	require.Len(t, units, 2)
	assert.Equal(t, "group 1", units[0].Name)
	assert.Equal(t, []string{"t"}, units[0].Requirements.Tolerations)
	assert.Equal(t, map[string]int{"p": 3}, units[0].Requirements.Pools, "sequential members take the maximum demand")

	snap := ts.GetSnapshot()
	assert.Equal(t, 2, snap.QueueLength)
	assert.Equal(t, "group 1", snap.QueueFront)

	// The legacy pair works on the first member of the unit.
	first := ts.GetNextTestToRun(context.Background())
	assert.Same(t, a1, first)
	assert.Equal(t, 1, ts.GetSnapshot().ActiveCount)
	assert.Equal(t, 0, ts.GetSnapshot().ResourcePoolAvailable["p"])
	ts.MarkTestComplete(first)
	assert.Equal(t, 0, ts.GetSnapshot().ActiveCount)
	assert.Equal(t, 3, ts.GetSnapshot().ResourcePoolAvailable["p"])
}

func TestNewSchedulerStillRejectsNegativeMemberDemand(t *testing.T) {
	f := &groupFixture{}
	g := f.group("1")
	a1, a2 := f.member(g, "a1"), f.member(g, "a2")
	a1.Resources.ResourcePools = map[string]int{"p": -1}
	a2.Resources.ResourcePools = map[string]int{"p": 2}
	_, err := ExtensionTestSpecs{a1, a2}.Run(context.Background(), &recordingWriter{}, 1,
		WithResourcePoolCapacity(map[string]int{"p": 2}))
	assert.ErrorContains(t, err, "negative demand")
}

// TestDecodeGroupResultsPerMember covers rules 1-3 of DecodeGroupResults for a child that exited
// successfully: each requested member is matched to its own record.
func TestDecodeGroupResultsPerMember(t *testing.T) {
	start, end := time.Now(), time.Now()
	record := func(name, result string) string {
		return `{"name":"` + name + `","result":"` + result + `","lifecycle":"blocking","duration":1,"startTime":null,"endTime":null,"output":""}` + "\n"
	}
	tests := []struct {
		name       string
		stdout     string
		names      []string
		wantResult []Result
		wantError  []string // substring per result, empty for none
	}{
		{
			name:       "results come back in request order whatever the output order",
			stdout:     record("b", "passed") + record("a", "failed"),
			names:      []string{"a", "b"},
			wantResult: []Result{ResultFailed, ResultPassed},
			wantError:  []string{"", ""},
		},
		{
			name:       "noise around the records is ignored",
			stdout:     "I0101 klog line\n" + record("a", "passed") + "[It] something\n" + record("b", "skipped"),
			names:      []string{"a", "b"},
			wantResult: []Result{ResultPassed, ResultSkipped},
			wantError:  []string{"", ""},
		},
		{
			name:       "a missing member fails, a reported one is kept",
			stdout:     record("a", "passed"),
			names:      []string{"a", "b"},
			wantResult: []Result{ResultPassed, ResultFailed},
			wantError:  []string{"", "no result for the test"},
		},
		{
			name:       "a duplicate record fails that member only",
			stdout:     record("a", "passed") + record("a", "passed") + record("b", "passed"),
			names:      []string{"a", "b"},
			wantResult: []Result{ResultFailed, ResultPassed},
			wantError:  []string{"2 results", ""},
		},
		{
			name:       "an invalid result type fails the member",
			stdout:     record("a", "bogus") + record("b", "passed"),
			names:      []string{"a", "b"},
			wantResult: []Result{ResultFailed, ResultPassed},
			wantError:  []string{`invalid result type "bogus"`, ""},
		},
		{
			name:       "unrequested records are mentioned in the diagnostics of failed members",
			stdout:     record("zzz", "passed") + record("a", "passed"),
			names:      []string{"a", "b"},
			wantResult: []Result{ResultPassed, ResultFailed},
			wantError:  []string{"", "unrequested tests: zzz"},
		},
		{
			name:       "no output at all fails everything",
			names:      []string{"a", "b"},
			wantResult: []Result{ResultFailed, ResultFailed},
			wantError:  []string{"no result", "no result"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stderr := bytes.NewBufferString("child stderr")
			var members ExtensionTestSpecs
			for _, name := range tt.names {
				members = append(members, &ExtensionTestSpec{Name: name, Lifecycle: LifecycleBlocking})
			}
			results := DecodeGroupResults(members, []byte(tt.stdout), stderr.Bytes(), nil, start, end)
			require.Len(t, results, len(tt.names))
			for i, r := range results {
				assert.Equal(t, tt.names[i], r.Name)
				assert.Equal(t, tt.wantResult[i], r.Result)
				if tt.wantError[i] != "" {
					assert.Contains(t, r.Error, tt.wantError[i])
					assert.Contains(t, r.Error, "child stderr", "child diagnostics are preserved")
				}
			}
		})
	}
}

// TestDecodeGroupResultsExitAndStreams covers what the exit status and stderr can change: rules 3 and 4
// of DecodeGroupResults, and that timestamps and lifecycles come from the parent when the child omits them.
func TestDecodeGroupResultsExitAndStreams(t *testing.T) {
	start := time.Now().UTC()
	end := start.Add(1234 * time.Millisecond)
	const a = `{"name":"a","result":"passed","lifecycle":"blocking"}` + "\n"
	const b = `{"name":"b","result":"passed"}` + "\n"
	const failed = `{"name":"b","result":"failed","error":"test failure"}` + "\n"
	const extra = `{"name":"other","result":"passed"}` + "\n"
	exit := errors.New("exit status 3")
	for _, tt := range []struct {
		name, stdout, stderr string
		exit                 error
		want                 []Result
		errorA, errorB       string
	}{
		{"unexplained exit", a + b, "", exit, []Result{ResultFailed, ResultFailed}, "exit status 3", "without reporting a blocking failure"},
		{"unrequested name with complete output", a + b + extra, "", nil, []Result{ResultFailed, ResultFailed}, "unrequested tests: other", "unrequested tests: other"},
		{"stderr cannot supply a result", b, a, exit, []Result{ResultFailed, ResultPassed}, "no result", ""},
		{"terminal failure explains exit", "  " + a + failed, "", exit, []Result{ResultPassed, ResultFailed}, "", "test failure"},
		{"initialization error survives long logs", "", "FRAMEWORK INITIALIZATION FAILED: no config\n" + strings.Repeat("x", 6000), exit, []Result{ResultFailed, ResultFailed}, "no config", "no config"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			members := ExtensionTestSpecs{{Name: "a", Lifecycle: LifecycleInforming}, {Name: "b", Lifecycle: LifecycleBlocking}}
			results := DecodeGroupResults(members, []byte(tt.stdout), []byte(tt.stderr), tt.exit, start, end)
			require.Len(t, results, 2)
			for i, r := range results {
				require.Equal(t, members[i].Name, r.Name)
				require.Equal(t, members[i].Lifecycle, r.Lifecycle)
				require.Equal(t, tt.want[i], r.Result)
				require.Equal(t, start, time.Time(*r.StartTime))
				require.Equal(t, end, time.Time(*r.EndTime))
				require.EqualValues(t, 1234, r.Duration)
				if want := []string{tt.errorA, tt.errorB}[i]; want != "" {
					require.Contains(t, r.Error, want)
				}
			}
		})
	}
}

func TestRunSingletonCompatibility(t *testing.T) {
	specs := ExtensionTestSpecs{{Name: "singleton", Lifecycle: LifecycleBlocking, Run: func(context.Context) *ExtensionTestResult {
		// A callback can supply its own historical timestamps. Its elapsed execution
		// time is still the fallback duration for an ordinary singleton.
		start := time.Unix(1, 0)
		return &ExtensionTestResult{Result: ResultFailed, StartTime: dbtime.Ptr(start), EndTime: dbtime.Ptr(start.Add(time.Hour))}
	}}}
	called := false
	specs.AddBeforeAll(func() { called = true })
	for _, n := range []int{0, -1} {
		_, err := specs.Run(context.Background(), &recordingWriter{}, n)
		require.ErrorContains(t, err, "max concurrency must be positive")
		require.False(t, called)
	}
	specs.AddAfterEach(func(r *ExtensionTestResult) { r.Result = ResultPassed })
	results, err := specs.Run(context.Background(), &recordingWriter{}, 1)
	require.EqualError(t, err, "1 tests failed")
	require.True(t, called)
	require.Len(t, results, 1)
	require.Equal(t, ResultPassed, results[0].Result)
	require.Less(t, results[0].Duration, time.Hour.Milliseconds())
}
