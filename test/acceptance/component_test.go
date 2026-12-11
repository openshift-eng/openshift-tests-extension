package acceptance

import (
	"context"
	"os"
	"testing"

	"github.com/openshift-eng/openshift-tests-extension/pkg/cmd"
	"github.com/openshift-eng/openshift-tests-extension/pkg/extension"
	et "github.com/openshift-eng/openshift-tests-extension/pkg/extension/extensiontests"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
)

// runComponentFixture registers two components with the same group and member names, so a child that
// re-executes in the wrong component reports the wrong Output.
func runComponentFixture() error {
	registry := extension.NewRegistry()
	for _, component := range []string{"first", "second"} {
		e := extension.NewExtension("test", "binary", component)
		group := et.NewGroup("1", "group", "fixture", func(_ context.Context, members et.ExtensionTestSpecs) []*et.ExtensionTestResult {
			var results []*et.ExtensionTestResult
			for _, m := range members {
				r := &et.ExtensionTestResult{Result: et.ResultPassed, Output: component}
				if m.Name == "A" && os.Getenv("OTE_TEST_FAIL_A") == "1" {
					r.Result = et.ResultFailed
				}
				results = append(results, r)
			}
			return results
		})
		specs := et.ExtensionTestSpecs{{Name: "A", Group: group, Lifecycle: et.LifecycleBlocking}, {Name: "B", Group: group, Lifecycle: et.LifecycleBlocking}}
		e.AddSpecs(specs)
		e.AddSuite(extension.Suite{Name: "test"})
		registry.Register(e)
	}
	root := &cobra.Command{}
	root.AddCommand(cmd.DefaultExtensionCommands(registry)...)
	return root.Execute()
}

func TestRunSuiteReexecutesSelectedComponent(t *testing.T) {
	for _, tt := range []struct {
		fail   string
		exit   int
		result et.Result
	}{{"0", 0, et.ResultPassed}, {"1", 1, et.ResultFailed}} {
		t.Run(string(tt.result), func(t *testing.T) {
			inv := executeBinary(t, os.Args[0], []string{"OTE_TEST_FAIL_A=" + tt.fail}, "run-suite", "--component", "test:binary:second", "test")
			require.Equal(t, tt.exit, inv.exit, inv.stderr)
			require.Len(t, inv.results, 2)
			for _, r := range inv.results {
				require.Equal(t, "second", r.Output)
			}
			require.Equal(t, tt.result, inv.result(t, "A").Result)
			require.Equal(t, et.ResultPassed, inv.result(t, "B").Result)
		})
	}
}

func TestCommandsRejectNonpositiveConcurrency(t *testing.T) {
	for _, n := range []string{"0", "-1"} {
		for _, args := range [][]string{{"run-suite", "example/ordered-group"}, {"run-test", "--require-group", "-n", step1, "-n", step2}} {
			inv := execute(t, nil, append(args, "--max-concurrency="+n)...)
			require.NotZero(t, inv.exit)
			require.Contains(t, inv.stderr, "max concurrency must be positive")
			require.Empty(t, inv.trace)
			require.Empty(t, inv.results)
		}
	}
}
