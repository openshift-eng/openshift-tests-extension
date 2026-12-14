package ginkgo

import (
	"testing"

	"github.com/onsi/ginkgo/v2/types"
	ext "github.com/openshift-eng/openshift-tests-extension/pkg/extension/extensiontests"
	"github.com/openshift-eng/openshift-tests-extension/pkg/util/sets"
)

func TestFindSpecReport(t *testing.T) {
	tests := []struct {
		name          string
		reports       types.SpecReports
		expectedState types.SpecState
	}{
		{
			name:          "empty reports returns zero-valued report",
			reports:       types.SpecReports{},
			expectedState: types.SpecStateInvalid,
		},
		{
			name: "passed spec with NumAttempts > 0",
			reports: types.SpecReports{
				{
					State:       types.SpecStatePassed,
					NumAttempts: 1,
				},
			},
			expectedState: types.SpecStatePassed,
		},
		{
			name: "failed spec with NumAttempts > 0",
			reports: types.SpecReports{
				{
					State:       types.SpecStateFailed,
					NumAttempts: 2,
				},
			},
			expectedState: types.SpecStateFailed,
		},
		{
			name: "pending spec has NumAttempts 0 - falls back to last report",
			reports: types.SpecReports{
				{
					State:       types.SpecStatePending,
					NumAttempts: 0,
				},
			},
			expectedState: types.SpecStatePending,
		},
		{
			name: "skipped spec has NumAttempts 0 - falls back to last report",
			reports: types.SpecReports{
				{
					State:       types.SpecStateSkipped,
					NumAttempts: 0,
				},
			},
			expectedState: types.SpecStateSkipped,
		},
		{
			name: "multiple reports picks attempted one over pending",
			reports: types.SpecReports{
				{
					State:       types.SpecStatePending,
					NumAttempts: 0,
				},
				{
					State:       types.SpecStatePassed,
					NumAttempts: 1,
				},
			},
			expectedState: types.SpecStatePassed,
		},
		{
			name: "multiple attempted reports picks last attempted",
			reports: types.SpecReports{
				{
					State:       types.SpecStatePassed,
					NumAttempts: 1,
				},
				{
					State:       types.SpecStateFailed,
					NumAttempts: 1,
				},
			},
			expectedState: types.SpecStateFailed,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := findSpecReport(tt.reports)
			if result.State != tt.expectedState {
				t.Errorf("findSpecReport() state = %v, want %v", result.State, tt.expectedState)
			}
		})
	}
}

func TestSuites(t *testing.T) {
	tests := []struct {
		name          string
		suiteNames    []string
		expectedLabel []string
	}{
		{
			name:          "single suite encodes slashes as dots",
			suiteNames:    []string{"openshift/conformance/parallel/candidate-03"},
			expectedLabel: []string{"suite:openshift.conformance.parallel.candidate-03"},
		},
		{
			name:          "multiple suites",
			suiteNames:    []string{"openshift/conformance/parallel/stable-05", "openshift/etcd-scaling"},
			expectedLabel: []string{"suite:openshift.conformance.parallel.stable-05", "suite:openshift.etcd-scaling"},
		},
		{
			name:          "no suites",
			suiteNames:    nil,
			expectedLabel: []string{},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			labels := Suites(test.suiteNames...)
			if len(labels) != len(test.expectedLabel) {
				t.Fatalf("expected %d labels, got %d: %v", len(test.expectedLabel), len(labels), labels)
			}
			for i, expected := range test.expectedLabel {
				if labels[i] != expected {
					t.Errorf("expected label %q, got %q", expected, labels[i])
				}
			}
		})
	}
}

func TestSuitesPanicsOnInvalidName(t *testing.T) {
	// Suite names are bounded to letters, digits, '-', '_' and '/':
	// everything else fails at the call site. This includes the
	// characters ginkgo rejects in labels, the reserved separators,
	// quotes/backslashes (which would break SuiteQualifier's CEL
	// expression) and whitespace (which ginkgo trims from labels at
	// registration, silently desynchronizing label and qualifier).
	for _, name := range []string{"", "openshift/conformance/test:1", "a/b&c", "a(b)", "a.b/c", "a,b", "a\"b", "a\\b", "stable ", " stable", "sta ble", "é"} {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Errorf("expected panic for suite name %q", name)
				}
			}()
			Suites(name)
		})
	}
}

func TestSuitesPanicsWithDotMessage(t *testing.T) {
	defer func() {
		expected := `invalid suite name "a.b/c": must not contain '.', which is reserved as the label encoding of '/'`
		if r := recover(); r != expected {
			t.Errorf("expected panic %q, got %v", expected, r)
		}
	}()
	Suites("a.b/c")
}

func TestGetSuites(t *testing.T) {
	tests := []struct {
		name           string
		labels         []string
		expectedSuites []string
	}{
		{
			name:           "suite labels are decoded back to suite names",
			labels:         []string{"Lifecycle:informing", "suite:openshift.conformance.parallel.active-02"},
			expectedSuites: []string{"openshift/conformance/parallel/active-02"},
		},
		{
			name:           "non-suite labels are ignored",
			labels:         []string{"Lifecycle:informing", "SLOW"},
			expectedSuites: nil,
		},
		{
			name:           "label without a value is ignored",
			labels:         []string{"suite"},
			expectedSuites: nil,
		},
		{
			name:           "label with an empty value is ignored",
			labels:         []string{"suite:"},
			expectedSuites: nil,
		},
		{
			name:           "label whose value decodes to an invalid name is ignored",
			labels:         []string{"suite:a.b:c"},
			expectedSuites: nil,
		},
		{
			name:           "differently cased prefix is ignored (no qualifier selects it)",
			labels:         []string{"Suite:a.b"},
			expectedSuites: nil,
		},
		{
			name:           "unencoded value is ignored (no qualifier selects it)",
			labels:         []string{"suite:a/b"},
			expectedSuites: nil,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			suites := GetSuites(test.labels)
			if len(suites) != len(test.expectedSuites) {
				t.Fatalf("expected %d suites, got %d: %v", len(test.expectedSuites), len(suites), suites)
			}
			for i, expected := range test.expectedSuites {
				if suites[i] != expected {
					t.Errorf("expected suite %q, got %q", expected, suites[i])
				}
			}
		})
	}
}

func TestSuiteQualifier(t *testing.T) {
	expected := `labels.exists(l, l=="suite:openshift.conformance.parallel.stable-05")`
	if got := SuiteQualifier("openshift/conformance/parallel/stable-05"); got != expected {
		t.Errorf("expected %q, got %q", expected, got)
	}
}

// TestSuiteQualifierFiltersSpecs runs the real CEL filter: a suite whose
// Qualifiers contain SuiteQualifier(name) must select exactly the specs
// decorated with Suites(name) — a malformed qualifier or an exact-match
// bug fails here rather than silently selecting nothing.
func TestSuiteQualifierFiltersSpecs(t *testing.T) {
	name := "openshift/conformance/parallel/candidate-03"
	specs := ext.ExtensionTestSpecs{
		{Name: "labeled", Labels: sets.New(Suites(name)[0])},
		{Name: "unlabeled", Labels: sets.New("SLOW")},
		{Name: "other suite", Labels: sets.New(Suites("openshift/conformance/parallel/candidate-04")[0])},
	}
	filtered, err := specs.Filter([]string{SuiteQualifier(name)})
	if err != nil {
		t.Fatalf("filter failed: %v", err)
	}
	if len(filtered) != 1 || filtered[0].Name != "labeled" {
		t.Fatalf("expected only the spec in %q, got %v", name, filtered)
	}
}
