// Unit tests of the Ginkgo adapter for ordered groups, on fake specs: placement and lifecycle checks at
// listing time, report matching and the suite-failure rule. Running real Ginkgo groups is covered by
// test/acceptance and by the fork's own tests.
package ginkgo

import (
	"context"
	"testing"

	"github.com/onsi/ginkgo/v2/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	ext "github.com/openshift-eng/openshift-tests-extension/pkg/extension/extensiontests"
)

type fakeSpec struct {
	text      string
	labels    []string
	container *types.OrderedContainerInfo
	locations []types.CodeLocation
}

func (f fakeSpec) OrderedContainer() (types.OrderedContainerInfo, bool) {
	if f.container == nil {
		return types.OrderedContainerInfo{}, false
	}
	return *f.container, true
}
func (f fakeSpec) CodeLocations() []types.CodeLocation  { return f.locations }
func (f fakeSpec) LeafNodeLocation() types.CodeLocation { return f.locations[len(f.locations)-1] }
func (f fakeSpec) Text() string                         { return f.text }
func (f fakeSpec) AppendText(string)                    {}
func (f fakeSpec) Labels() []string                     { return f.labels }

func TestValidateOrderedGroupPlacement(t *testing.T) {
	tests := []struct {
		name    string
		spec    fakeSpec
		wantErr bool
	}{
		{name: "not ordered", spec: fakeSpec{text: "plain"}},
		{name: "plain Ordered", spec: fakeSpec{text: "o", container: &types.OrderedContainerInfo{ID: 1}}},
		{name: "opted-in outermost container", spec: fakeSpec{
			text: "g", labels: []string{"OrderedGroup"}, container: &types.OrderedContainerInfo{ID: 1, MarkedOrderedGroup: true}}},
		{name: "label on a nested container of a plain Ordered one", wantErr: true, spec: fakeSpec{
			text: "n", labels: []string{"OrderedGroup"}, container: &types.OrderedContainerInfo{ID: 1, MarkedOrderedGroup: false}}},
		{name: "label on a node that is not Ordered", wantErr: true, spec: fakeSpec{
			text: "x", labels: []string{"OrderedGroup"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateOrderedGroupPlacement(tt.spec)
			if tt.wantErr {
				assert.ErrorContains(t, err, "outermost Ordered container")
				return
			}
			assert.NoError(t, err)
		})
	}
}

func loc(line int) types.CodeLocation { return types.CodeLocation{FileName: "f.go", LineNumber: line} }

func TestOrderedGroupsAdd(t *testing.T) {
	group1 := &types.OrderedContainerInfo{ID: 1, Text: "g", MarkedOrderedGroup: true}
	member := func(name string, line int) (*ext.ExtensionTestSpec, fakeSpec) {
		return &ext.ExtensionTestSpec{Name: name}, fakeSpec{text: name, container: group1, locations: []types.CodeLocation{loc(1), loc(line)}}
	}

	t.Run("members of one container share one group", func(t *testing.T) {
		groups := newOrderedGroups(&ginkgoRunner{})
		a, aSpec := member("a", 2)
		b, bSpec := member("b", 3)
		groups.add(a, aSpec)
		groups.add(b, bSpec)
		require.NoError(t, groups.err())
		require.NotNil(t, a.Group)
		assert.Same(t, a.Group, b.Group)
		assert.Equal(t, "1", a.Group.ID)
		assert.Equal(t, "g", a.Group.Name)
		assert.True(t, a.Group.Runnable())
		assert.Equal(t, "ordered", a.Group.Kind)
	})

	t.Run("specs outside an opted-in container get no group", func(t *testing.T) {
		groups := newOrderedGroups(&ginkgoRunner{})
		plain := &ext.ExtensionTestSpec{Name: "p"}
		groups.add(plain, fakeSpec{text: "p", container: &types.OrderedContainerInfo{ID: 2}})
		require.NoError(t, groups.err())
		assert.Nil(t, plain.Group)
	})

	t.Run("duplicate names within a group are rejected", func(t *testing.T) {
		groups := newOrderedGroups(&ginkgoRunner{})
		a1, a1Spec := member("a", 2)
		a2, a2Spec := member("a", 3)
		groups.add(a1, a1Spec)
		groups.add(a2, a2Spec)
		assert.ErrorContains(t, groups.err(), "more than one test with this name")
	})

	t.Run("members with different lifecycles are rejected", func(t *testing.T) {
		groups := newOrderedGroups(&ginkgoRunner{})
		a, aSpec := member("a", 2)
		b, bSpec := member("b", 3)
		a.Lifecycle, b.Lifecycle = ext.LifecycleBlocking, ext.LifecycleInforming
		groups.add(a, aSpec)
		groups.add(b, bSpec)
		assert.ErrorContains(t, groups.err(), "mixes lifecycles")
	})

	t.Run("misplaced labels are rejected", func(t *testing.T) {
		groups := newOrderedGroups(&ginkgoRunner{})
		groups.add(&ext.ExtensionTestSpec{Name: "x"}, fakeSpec{text: "x", labels: []string{"OrderedGroup"}})
		assert.ErrorContains(t, groups.err(), "outermost Ordered container")
	})
}

func TestOrderedGroupRunIgnoresNonMembers(t *testing.T) {
	groups := newOrderedGroups(&ginkgoRunner{})
	stranger := &ext.ExtensionTestSpec{Name: "s"}
	group := newOrderedGroup(groups.runner, "1", "g")
	results := group.run(context.Background(), ext.ExtensionTestSpecs{stranger})
	assert.Equal(t, []*ext.ExtensionTestResult{nil}, results)
}

func TestReportPoolTake(t *testing.T) {
	report := func(text string, line int) types.SpecReport {
		return types.SpecReport{LeafNodeText: text, LeafNodeLocation: loc(line)}
	}
	member := func(text string, line int) groupMember {
		return groupMember{spec: fakeSpec{text: text}, leafLocation: loc(line).String()}
	}
	reports := types.SpecReports{report("other", 20), report("entry", 10), report("entry", 11), report("entry", 10)}
	pool := newReportPool(reports)

	assert.Same(t, &reports[1], pool.take(member("entry", 10)), "first match wins")
	assert.Same(t, &reports[3], pool.take(member("entry", 10)), "a report is used once; same text at another location doesn't match")
	assert.Nil(t, pool.take(member("entry", 10)), "no unused report left")
	assert.Same(t, &reports[0], pool.take(member("other", 20)))
	assert.Nil(t, pool.take(member("missing", 30)))
}

func TestFailOnUnattributedSuiteFailure(t *testing.T) {
	timedOut := types.Report{SuiteSucceeded: false, SpecialSuiteFailureReasons: []string{"Suite Timeout Elapsed"}}
	tests := []struct {
		name   string
		report types.Report
		in     []ext.Result // nil entry: no result for that test
		want   []ext.Result
	}{
		{
			name:   "a successful suite changes nothing",
			report: types.Report{SuiteSucceeded: true},
			in:     []ext.Result{ext.ResultPassed, ext.ResultSkipped},
			want:   []ext.Result{ext.ResultPassed, ext.ResultSkipped},
		},
		{
			name:   "a suite failure no member reports fails every member",
			report: timedOut,
			in:     []ext.Result{ext.ResultPassed, ext.ResultSkipped},
			want:   []ext.Result{ext.ResultFailed, ext.ResultFailed},
		},
		{
			name:   "a member failure already carries it, the rest keep their outcome",
			report: timedOut,
			in:     []ext.Result{ext.ResultFailed, ext.ResultSkipped},
			want:   []ext.Result{ext.ResultFailed, ext.ResultSkipped},
		},
		{
			name:   "a suite failure without a reason changes nothing",
			report: types.Report{SuiteSucceeded: false},
			in:     []ext.Result{ext.ResultPassed},
			want:   []ext.Result{ext.ResultPassed},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			results := make([]*ext.ExtensionTestResult, len(tt.in))
			for i, r := range tt.in {
				results[i] = &ext.ExtensionTestResult{Result: r}
			}
			failOnUnattributedSuiteFailure(tt.report, append(results, nil))
			for i, r := range results {
				assert.Equal(t, tt.want[i], r.Result, "result %d", i)
			}
		})
	}
}
