package ginkgo

import (
	"testing"

	"github.com/onsi/ginkgo/v2/types"
	"github.com/stretchr/testify/assert"
)

type fakeSpec struct {
	text      string
	labels    []string
	container *types.OrderedContainerInfo
}

func (f fakeSpec) OrderedContainer() (types.OrderedContainerInfo, bool) {
	if f.container == nil {
		return types.OrderedContainerInfo{}, false
	}
	return *f.container, true
}
func (f fakeSpec) CodeLocations() []types.CodeLocation { return nil }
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
