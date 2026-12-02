package extensiontests

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/openshift-eng/openshift-tests-extension/pkg/dbtime"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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

// groupFixture creates members of the group with the given ID. Every member gets its own OrderedGroup
// value with the recorded runner, so a test can take the runner away from a single member.
type groupFixture struct {
	mu        sync.Mutex
	runGroups [][]string                                  // member names of each OrderedGroup.Run call
	runs      []string                                    // names run through the ordinary path
	respond   func(names []string) []*ExtensionTestResult // results index-aligned with names
}

func (f *groupFixture) member(name, groupID string) *ExtensionTestSpec {
	return &ExtensionTestSpec{
		Name:         name,
		Lifecycle:    LifecycleBlocking,
		OrderedGroup: &OrderedGroup{ID: groupID, Name: "group " + groupID, Run: f.runGroup},
		Run: func(context.Context) *ExtensionTestResult {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.runs = append(f.runs, name)
			return &ExtensionTestResult{Name: name, Result: ResultPassed}
		},
	}
}

func (f *groupFixture) runGroup(_ context.Context, members ExtensionTestSpecs) []*ExtensionTestResult {
	f.mu.Lock()
	defer f.mu.Unlock()
	names := members.Names()
	f.runGroups = append(f.runGroups, names)
	if f.respond != nil {
		return f.respond(names)
	}
	var out []*ExtensionTestResult
	for _, n := range names {
		out = append(out, &ExtensionTestResult{Name: n, Result: ResultPassed})
	}
	return out
}

func (f *groupFixture) plain(name string) *ExtensionTestSpec {
	return &ExtensionTestSpec{Name: name, Lifecycle: LifecycleBlocking, Run: func(context.Context) *ExtensionTestResult {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.runs = append(f.runs, name)
		return &ExtensionTestResult{Name: name, Result: ResultPassed}
	}}
}

func TestExtensionTestSpecs_Run_OrderedGroup(t *testing.T) {
	t.Run("all members of one group run with a single group Run call", func(t *testing.T) {
		f := &groupFixture{}
		w := &recordingWriter{}
		results, err := ExtensionTestSpecs{f.member("a1", "1"), f.member("a2", "1"), f.member("a3", "1")}.
			Run(context.Background(), w, 4)
		require.NoError(t, err)
		assert.Equal(t, [][]string{{"a1", "a2", "a3"}}, f.runGroups)
		assert.Empty(t, f.runs)
		assert.Equal(t, []string{"a1", "a2", "a3"}, w.names)
		assert.Len(t, results, 3)
		for _, r := range results {
			assert.Equal(t, LifecycleBlocking, r.Lifecycle)
			assert.NotNil(t, r.StartTime)
			assert.NotNil(t, r.EndTime)
		}
	})

	t.Run("a missing result is a failure, and keeps the member's lifecycle", func(t *testing.T) {
		f := &groupFixture{respond: func([]string) []*ExtensionTestResult {
			return []*ExtensionTestResult{{Name: "a1", Result: ResultPassed}, nil}
		}}
		informing := f.member("a2", "1")
		informing.Lifecycle = LifecycleInforming
		results, err := ExtensionTestSpecs{f.member("a1", "1"), informing}.Run(context.Background(), &recordingWriter{}, 1)
		assert.NoError(t, err, "an informing failure is not terminal")
		require.Len(t, results, 2)
		assert.Equal(t, ResultPassed, results[0].Result)
		assert.Equal(t, ResultFailed, results[1].Result)
		assert.Equal(t, LifecycleInforming, results[1].Lifecycle)
		assert.Contains(t, results[1].Error, "no result")
	})

	t.Run("a short result slice fails the members without a result", func(t *testing.T) {
		f := &groupFixture{respond: func(names []string) []*ExtensionTestResult {
			return []*ExtensionTestResult{{Name: names[0], Result: ResultPassed}}
		}}
		results, err := ExtensionTestSpecs{f.member("a1", "1"), f.member("a2", "1")}.Run(context.Background(), &recordingWriter{}, 1)
		assert.EqualError(t, err, "1 tests failed")
		require.Len(t, results, 2)
		assert.Equal(t, "a2", results[1].Name)
		assert.Contains(t, results[1].Error, "no result")
	})

	t.Run("a missing blocking result fails the run", func(t *testing.T) {
		f := &groupFixture{respond: func([]string) []*ExtensionTestResult { return nil }}
		_, err := ExtensionTestSpecs{f.member("a1", "1"), f.member("a2", "1")}.Run(context.Background(), &recordingWriter{}, 1)
		assert.EqualError(t, err, "2 tests failed")
	})

	t.Run("unknown result types are normalized to failed", func(t *testing.T) {
		f := &groupFixture{respond: func(names []string) []*ExtensionTestResult {
			return []*ExtensionTestResult{{Name: names[0], Result: ""}, {Name: names[1], Result: ResultSkipped}}
		}}
		results, err := ExtensionTestSpecs{f.member("a1", "1"), f.member("a2", "1")}.Run(context.Background(), &recordingWriter{}, 1)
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
		results, err := ExtensionTestSpecs{f.member("a1", "1"), f.member("a2", "1")}.Run(context.Background(), &recordingWriter{}, 1)
		require.NoError(t, err)
		assert.Equal(t, int64(2000), results[0].Duration)
		assert.Equal(t, int64(7), results[1].Duration, "an explicit duration is preserved")
	})

	t.Run("hooks run per member, and BeforeAll/AfterAll once", func(t *testing.T) {
		f := &groupFixture{}
		specs := ExtensionTestSpecs{f.member("a1", "1"), f.member("a2", "1")}
		var mu sync.Mutex
		var before, after []string
		beforeAll, afterAll := 0, 0
		specs.AddBeforeAll(func() { beforeAll++ })
		specs.AddAfterAll(func() { afterAll++ })
		specs.AddBeforeEach(func(s ExtensionTestSpec) { mu.Lock(); before = append(before, s.Name); mu.Unlock() })
		specs.AddAfterEach(func(r *ExtensionTestResult) { mu.Lock(); after = append(after, r.Name); mu.Unlock() })

		_, err := specs.Run(context.Background(), &recordingWriter{}, 1)
		require.NoError(t, err)
		assert.Equal(t, []string{"a1", "a2"}, before)
		assert.Equal(t, []string{"a1", "a2"}, after)
		assert.Equal(t, 1, beforeAll)
		assert.Equal(t, 1, afterAll)
	})

	t.Run("hooks bracket the group run", func(t *testing.T) {
		f := &groupFixture{}
		var events []string
		f.respond = func(names []string) []*ExtensionTestResult {
			events = append(events, "run")
			var out []*ExtensionTestResult
			for _, n := range names {
				out = append(out, &ExtensionTestResult{Name: n, Result: ResultPassed})
			}
			return out
		}
		specs := ExtensionTestSpecs{f.member("a1", "1"), f.member("a2", "1")}
		specs.AddBeforeEach(func(s ExtensionTestSpec) { events = append(events, "before "+s.Name) })
		specs.AddAfterEach(func(r *ExtensionTestResult) { events = append(events, "after "+r.Name) })

		_, err := specs.Run(context.Background(), &recordingWriter{}, 1)
		require.NoError(t, err)
		assert.Equal(t, []string{"before a1", "before a2", "run", "after a1", "after a2"}, events)
	})

	t.Run("a cancelled context starts nothing, but AfterAll still runs", func(t *testing.T) {
		f := &groupFixture{}
		specs := ExtensionTestSpecs{f.member("a1", "1"), f.member("a2", "1")}
		beforeAll, afterAll, beforeEach := 0, 0, 0
		specs.AddBeforeAll(func() { beforeAll++ })
		specs.AddAfterAll(func() { afterAll++ })
		specs.AddBeforeEach(func(ExtensionTestSpec) { beforeEach++ })

		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		w := &recordingWriter{}
		results, err := specs.Run(ctx, w, 1)
		require.NoError(t, err)
		assert.Empty(t, results)
		assert.Empty(t, w.names)
		assert.Empty(t, f.runGroups)
		assert.Zero(t, beforeEach)
		assert.Equal(t, 1, beforeAll)
		assert.Equal(t, 1, afterAll)
	})

	// Everything below must take the existing path and never call the group runner.
	existingPath := map[string]func(f *groupFixture) ExtensionTestSpecs{
		"a single member of a group": func(f *groupFixture) ExtensionTestSpecs {
			return ExtensionTestSpecs{f.member("a1", "1")}
		},
		"group members mixed with other specs": func(f *groupFixture) ExtensionTestSpecs {
			return ExtensionTestSpecs{f.member("a1", "1"), f.member("a2", "1"), f.plain("p")}
		},
		"members of different groups": func(f *groupFixture) ExtensionTestSpecs {
			return ExtensionTestSpecs{f.member("a1", "1"), f.member("b1", "2")}
		},
		"members without an ID": func(f *groupFixture) ExtensionTestSpecs {
			return ExtensionTestSpecs{f.member("a1", ""), f.member("a2", "")}
		},
		"a later member without a group runner": func(f *groupFixture) ExtensionTestSpecs {
			a1, a2 := f.member("a1", "1"), f.member("a2", "1")
			a2.OrderedGroup.Run = nil
			return ExtensionTestSpecs{a1, a2}
		},
		"members without a group runner": func(f *groupFixture) ExtensionTestSpecs {
			a1, a2 := f.member("a1", "1"), f.member("a2", "1")
			a1.OrderedGroup.Run, a2.OrderedGroup.Run = nil, nil
			return ExtensionTestSpecs{a1, a2}
		},
	}
	for name, build := range existingPath {
		t.Run(name+" takes the existing path", func(t *testing.T) {
			f := &groupFixture{}
			specs := build(f)
			results, err := specs.Run(context.Background(), &recordingWriter{}, 2)
			require.NoError(t, err)
			assert.Empty(t, f.runGroups)
			assert.ElementsMatch(t, specs.Names(), f.runs)
			assert.Len(t, results, len(specs))
		})
	}
}

func TestExtensionTestSpecs_Run_OrderedGroupValidation(t *testing.T) {
	tests := map[string]func(f *groupFixture) (ExtensionTestSpecs, []SchedulerOption, string){
		"nil spec": func(f *groupFixture) (ExtensionTestSpecs, []SchedulerOption, string) {
			return ExtensionTestSpecs{f.member("a1", "1"), nil}, nil, "must not be nil"
		},
		"duplicate spec pointer": func(f *groupFixture) (ExtensionTestSpecs, []SchedulerOption, string) {
			a1 := f.member("a1", "1")
			return ExtensionTestSpecs{a1, a1}, nil, "same spec pointer more than once"
		},
		"invalid resource demand": func(f *groupFixture) (ExtensionTestSpecs, []SchedulerOption, string) {
			a1, a2 := f.member("a1", "1"), f.member("a2", "1")
			a2.Resources.ResourcePools = map[string]int{"p": -1}
			return ExtensionTestSpecs{a1, a2}, []SchedulerOption{WithResourcePoolCapacity(map[string]int{"p": 1})}, "negative demand"
		},
	}
	for name, build := range tests {
		t.Run(name+" is rejected before hooks and the group runner", func(t *testing.T) {
			f := &groupFixture{}
			specs, opts, wantErr := build(f)
			beforeAll := 0
			for _, s := range specs {
				if s != nil {
					s.beforeAll = append(s.beforeAll, &OneTimeTask{fn: func() { beforeAll++ }})
				}
			}
			results, err := specs.Run(context.Background(), &recordingWriter{}, 1, opts...)
			assert.ErrorContains(t, err, wantErr)
			assert.Nil(t, results)
			assert.Zero(t, beforeAll)
			assert.Empty(t, f.runGroups)
		})
	}
}
