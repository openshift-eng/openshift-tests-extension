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
func (f fakeSpec) CodeLocations() []types.CodeLocation { return f.locations }
func (f fakeSpec) Text() string                        { return f.text }
func (f fakeSpec) AppendText(string)                   {}
func (f fakeSpec) Labels() []string                    { return f.labels }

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
		require.NotNil(t, a.OrderedGroup)
		assert.Same(t, a.OrderedGroup, b.OrderedGroup)
		assert.Equal(t, "1", a.OrderedGroup.ID)
		assert.Equal(t, "g", a.OrderedGroup.Name)
		assert.NotNil(t, a.OrderedGroup.Run)
	})

	t.Run("specs outside an opted-in container get no group", func(t *testing.T) {
		groups := newOrderedGroups(&ginkgoRunner{})
		plain := &ext.ExtensionTestSpec{Name: "p"}
		groups.add(plain, fakeSpec{text: "p", container: &types.OrderedContainerInfo{ID: 2}})
		require.NoError(t, groups.err())
		assert.Nil(t, plain.OrderedGroup)
	})

	t.Run("duplicate names within a group are rejected", func(t *testing.T) {
		groups := newOrderedGroups(&ginkgoRunner{})
		a1, a1Spec := member("a", 2)
		a2, a2Spec := member("a", 3)
		groups.add(a1, a1Spec)
		groups.add(a2, a2Spec)
		assert.ErrorContains(t, groups.err(), "more than one test with this name")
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

func TestMatchReports(t *testing.T) {
	report := func(text string, line int) types.SpecReport {
		return types.SpecReport{LeafNodeText: text, LeafNodeLocation: loc(line)}
	}
	members := []groupMember{
		{spec: fakeSpec{text: "entry"}, leafLocation: loc(10).String()},
		{spec: fakeSpec{text: "entry"}, leafLocation: loc(10).String()},
		{spec: fakeSpec{text: "other"}, leafLocation: loc(20).String()},
		{spec: fakeSpec{text: "missing"}, leafLocation: loc(30).String()},
	}
	reports := types.SpecReports{report("other", 20), report("entry", 10), report("entry", 11), report("entry", 10)}

	matched := matchReports(reports, members)
	require.Len(t, matched, 4)
	assert.Same(t, &reports[1], matched[0], "first match wins")
	assert.Same(t, &reports[3], matched[1], "a report is used once; same text at another location doesn't match")
	assert.Same(t, &reports[0], matched[2])
	assert.Nil(t, matched[3])
}
