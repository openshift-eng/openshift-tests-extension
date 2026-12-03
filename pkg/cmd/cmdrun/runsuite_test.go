package cmdrun

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/openshift-eng/openshift-tests-extension/pkg/extension/extensiontests"
)

func spec(name, groupID, groupName string) *extensiontests.ExtensionTestSpec {
	s := &extensiontests.ExtensionTestSpec{Name: name}
	if groupID != "" {
		s.OrderedGroup = &extensiontests.OrderedGroup{ID: groupID, Name: groupName}
	}
	return s
}

func TestCheckNoOrderedGroups(t *testing.T) {
	tests := []struct {
		name    string
		specs   extensiontests.ExtensionTestSpecs
		wantErr []string
	}{
		{
			name:  "specs without a group pass",
			specs: extensiontests.ExtensionTestSpecs{spec("a", "", ""), spec("b", "", "")},
		},
		{
			name:  "a single selected member passes",
			specs: extensiontests.ExtensionTestSpecs{spec("a1", "1", "[sig-x] Foo"), spec("b", "", "")},
		},
		{
			name:    "two members fail and the error names the group",
			specs:   extensiontests.ExtensionTestSpecs{spec("a1", "1", "[sig-x] Foo"), spec("a2", "1", "[sig-x] Foo")},
			wantErr: []string{`"[sig-x] Foo" (2 tests)`, "only supported when run via openshift-tests"},
		},
		{
			name: "every offending group is named, single members are not",
			specs: extensiontests.ExtensionTestSpecs{
				spec("a1", "1", "[sig-x] Foo"), spec("b1", "2", "[sig-y] Bar"), spec("c1", "3", "[sig-z] Baz"),
				spec("a2", "1", "[sig-x] Foo"), spec("b2", "2", "[sig-y] Bar"), spec("b3", "2", "[sig-y] Bar"),
			},
			wantErr: []string{`"[sig-x] Foo" (2 tests)`, `"[sig-y] Bar" (3 tests)`},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := checkNoOrderedGroups(tt.specs)
			if len(tt.wantErr) == 0 {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			for _, want := range tt.wantErr {
				assert.Contains(t, err.Error(), want)
			}
			assert.NotContains(t, err.Error(), "Baz")
		})
	}
}
