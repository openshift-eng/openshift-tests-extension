package ginkgo

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/ginkgo/v2/types"

	"github.com/openshift-eng/openshift-tests-extension/pkg/dbtime"
	"github.com/openshift-eng/openshift-tests-extension/pkg/util/sets"

	ext "github.com/openshift-eng/openshift-tests-extension/pkg/extension/extensiontests"
)

// orderedGroups collects the members of the ordered groups (containers decorated with g.OrderedGroup())
// while the suite is walked, and records the errors found on the way.
type orderedGroups struct {
	runner *ginkgoRunner
	byID   map[uint]*orderedGroup
	errs   []error
}

func newOrderedGroups(runner *ginkgoRunner) *orderedGroups {
	return &orderedGroups{runner: runner, byID: map[uint]*orderedGroup{}}
}

// add registers testCase, which runs spec, with the ordered group of spec, if any, and sets
// testCase.OrderedGroup. It must be called in definition order.
func (g *orderedGroups) add(testCase *ext.ExtensionTestSpec, spec types.TestSpec) {
	if err := validateOrderedGroupPlacement(spec); err != nil {
		g.errs = append(g.errs, err)
		return
	}
	container, ok := spec.OrderedContainer()
	if !ok || !container.MarkedOrderedGroup {
		return
	}

	group, ok := g.byID[container.ID]
	if !ok {
		group = newOrderedGroup(g.runner, strconv.FormatUint(uint64(container.ID), 10), container.Text)
		g.byID[container.ID] = group
	}
	if err := group.add(testCase, spec); err != nil {
		g.errs = append(g.errs, err)
	}
}

// err returns the errors found while adding specs.
func (g *orderedGroups) err() error {
	return errors.Join(g.errs...)
}

// orderedGroup is one ordered group: the extension view of it, shared by all its members, and the Ginkgo
// specs behind the members.
type orderedGroup struct {
	info    *ext.OrderedGroup
	members map[*ext.ExtensionTestSpec]groupMember
	names   sets.Set[string]
	runner  *ginkgoRunner
}

// groupMember is the Ginkgo side of one member of an ordered group.
type groupMember struct {
	spec         types.TestSpec
	leafLocation string // code location of the It, used to match the spec report
	index        int    // position in definition order
}

func newOrderedGroup(runner *ginkgoRunner, id, name string) *orderedGroup {
	group := &orderedGroup{
		members: map[*ext.ExtensionTestSpec]groupMember{},
		names:   sets.New[string](),
		runner:  runner,
	}
	group.info = &ext.OrderedGroup{ID: id, Name: name, Run: group.run}
	return group
}

func (g *orderedGroup) add(testCase *ext.ExtensionTestSpec, spec types.TestSpec) error {
	testCase.OrderedGroup = g.info
	if g.names.Has(testCase.Name) {
		return fmt.Errorf("%q: ordered group %q has more than one test with this name; names must be unique within a group",
			testCase.Name, g.info.Name)
	}
	g.names.Insert(testCase.Name)

	locations := spec.CodeLocations()
	g.members[testCase] = groupMember{
		spec:         spec,
		leafLocation: locations[len(locations)-1].String(),
		index:        len(g.members),
	}
	return nil
}

// run runs the given members in a single Ginkgo run, in definition order, so BeforeAll/AfterAll run once
// and specs after a failure are skipped. It implements ext.OrderedGroup.Run: results are index-aligned
// with tests, and a test that isn't a member of the group or got no report gets nil.
func (g *orderedGroup) run(_ context.Context, tests ext.ExtensionTestSpecs) []*ext.ExtensionTestResult {
	// Positions in tests of the members to run, sorted into definition order.
	var order []int
	for i, test := range tests {
		if _, ok := g.members[test]; ok {
			order = append(order, i)
		}
	}
	slices.SortFunc(order, func(a, b int) int { return g.members[tests[a]].index - g.members[tests[b]].index })

	members := make([]groupMember, len(order))
	ginkgoSpecs := make([]types.TestSpec, len(order))
	for i, pos := range order {
		members[i] = g.members[tests[pos]]
		ginkgoSpecs[i] = members[i].spec
	}

	results := make([]*ext.ExtensionTestResult, len(tests))
	reports, err := g.runner.runSpecGroup(ginkgoSpecs)
	if err != nil {
		for _, pos := range order {
			results[pos] = &ext.ExtensionTestResult{
				Result: ext.ResultFailed,
				Error:  fmt.Sprintf("couldn't configure ginkgo: %v", err),
			}
		}
		return results
	}

	for i, report := range matchReports(reports, members) {
		if report == nil {
			continue
		}
		result := &ext.ExtensionTestResult{Name: tests[order[i]].Name}
		specReportToResult(result, *report)
		if !report.StartTime.IsZero() {
			result.StartTime = dbtime.Ptr(report.StartTime.UTC())
		}
		if !report.EndTime.IsZero() {
			result.EndTime = dbtime.Ptr(report.EndTime.UTC())
		}
		results[order[i]] = result
	}
	return results
}

// matchReports returns the report of each member, index-aligned with members, or nil for a member without
// one. It matches on the leaf location and the full text: text alone is ambiguous for members with the
// same text, e.g. table entries. Each report is used once.
func matchReports(reports types.SpecReports, members []groupMember) []*types.SpecReport {
	matched := make([]*types.SpecReport, len(members))
	used := make([]bool, len(reports))
	for i, m := range members {
		for j := range reports {
			if !used[j] && reports[j].LeafNodeLocation.String() == m.leafLocation && reports[j].FullText() == m.spec.Text() {
				used[j] = true
				matched[i] = &reports[j]
				break
			}
		}
	}
	return matched
}

// validateOrderedGroupPlacement fails when the spec carries the OrderedGroup label but its outermost Ordered
// container is not the one decorated with it. The label is inherited by nested specs, so this means it sits on a
// nested Ordered container or on a node that is not Ordered; either way it would silently not group.
func validateOrderedGroupPlacement(spec types.TestSpec) error {
	if container, ok := spec.OrderedContainer(); ok && container.MarkedOrderedGroup {
		return nil
	}
	if slices.Contains(spec.Labels(), ginkgo.OrderedGroupLabel) {
		return fmt.Errorf("%q: g.OrderedGroup() must decorate the outermost Ordered container", spec.Text())
	}
	return nil
}
