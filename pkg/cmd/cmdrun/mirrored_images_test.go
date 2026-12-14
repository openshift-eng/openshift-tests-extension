package cmdrun_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/openshift-eng/openshift-tests-extension/pkg/cmd/cmdrun"
	"github.com/openshift-eng/openshift-tests-extension/pkg/extension"
	et "github.com/openshift-eng/openshift-tests-extension/pkg/extension/extensiontests"
	"github.com/openshift-eng/openshift-tests-extension/pkg/ginkgo"
	"github.com/openshift-eng/openshift-tests-extension/pkg/images"
)

const original = "quay.io/example/tool:v1"

// Act as a small extension binary for both the initial command and any
// run-test children that the suite runner starts.
func TestMain(m *testing.M) {
	if len(os.Args) < 2 || (os.Args[1] != "run-test" && os.Args[1] != "run-suite") {
		os.Exit(m.Run())
	}
	ext := extension.NewExtension("test", "payload", "example").AddSuite(extension.Suite{Name: "all"})
	for _, name := range []string{"first", "second"} {
		ext.AddSpecs(et.ExtensionTestSpecs{{
			Name: name,
			Run: func(context.Context) *et.ExtensionTestResult {
				return &et.ExtensionTestResult{Name: name, Result: et.ResultPassed, Output: images.LocationFor(original)}
			},
			RunParallel: func(ctx context.Context) *et.ExtensionTestResult {
				return ginkgo.SpawnProcessToRunTest(ctx, name, time.Minute)
			},
		}})
	}
	group := et.NewGroup("group", "group", "fixture", func(_ context.Context, members et.ExtensionTestSpecs) []*et.ExtensionTestResult {
		var results []*et.ExtensionTestResult
		for _, member := range members {
			results = append(results, &et.ExtensionTestResult{Name: member.Name, Result: et.ResultPassed, Output: images.LocationFor(original)})
		}
		return results
	})
	ext.AddSpecs(et.ExtensionTestSpecs{{Name: "group one", Group: group}, {Name: "group two", Group: group}})
	registry := extension.NewRegistry()
	registry.Register(ext)
	root := &cobra.Command{}
	root.AddCommand(cmdrun.NewRunTestCommand(registry), cmdrun.NewRunSuiteCommand(registry))
	if err := root.Execute(); err != nil {
		os.Exit(1)
	}
	os.Exit(0)
}

func TestMirroredImages(t *testing.T) {
	const mirror = "mirror.example.com/tests:tool-v1"
	dir := t.TempDir()
	const file = "mirror list.json"
	if err := os.WriteFile(filepath.Join(dir, file), []byte(fmt.Sprintf(`{%q:%q}`, original, mirror)), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args  []string
		want  string
		count int
	}{
		{[]string{"run-test", "first"}, original, 1},
		{[]string{"run-test", "first", "--mirrored-images", file}, mirror, 1},
		{[]string{"run-suite", "all", "--mirrored-images", file}, mirror, 4},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			cmd := exec.Command(os.Args[0], tc.args...)
			cmd.Dir = dir
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("%v: %s", err, out)
			}
			var results et.ExtensionTestResults
			if err := json.Unmarshal(out, &results); err != nil || len(results) != tc.count {
				t.Fatalf("expected %d JSON results, got %s (%v)", tc.count, out, err)
			}
			for _, r := range results {
				if r.Output != tc.want || r.Result != et.ResultPassed {
					t.Errorf("%s: got %s, %q; want passed, %q", r.Name, r.Result, r.Output, tc.want)
				}
			}
		})
	}
}
