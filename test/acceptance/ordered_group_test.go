// Package acceptance runs a real extension binary to check how groups are dispatched across processes.
package acceptance

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/openshift-eng/openshift-tests-extension/pkg/extension/extensiontests"
)

const (
	step1     = "[sig-testing] openshift-tests-extension ordered group step 1"
	step2     = "[sig-testing] openshift-tests-extension ordered group step 2"
	singleton = "[sig-testing] openshift-tests-extension should support passing tests"
)

var binary string

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && (os.Args[1] == "run-suite" || os.Args[1] == "run-test") {
		if err := runComponentFixture(); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(run(m))
}

func run(m *testing.M) int {
	dir, err := os.MkdirTemp("", "ote-acceptance")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer os.RemoveAll(dir)

	_, thisFile, _, _ := runtime.Caller(0)
	root := filepath.Join(filepath.Dir(thisFile), "..", "..")
	binary = filepath.Join(dir, "example-tests")
	build := exec.Command("go", "build", "-o", binary, "./cmd/example-tests")
	build.Dir = root
	build.Env = append(os.Environ(), "GO_COMPLIANCE_POLICY=exempt_all")
	if out, err := build.CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "building example-tests: %v\n%s", err, out)
		return 1
	}
	return m.Run()
}

type traceEntry struct {
	Event string   `json:"event"`
	PID   int      `json:"pid"`
	PPID  int      `json:"ppid"`
	Env   string   `json:"env"`
	Args  []string `json:"args"`
}

type invocation struct {
	pid     int // of the process we started, the controller
	exit    int
	results []extensiontests.ExtensionTestResult
	trace   []traceEntry
	stderr  string
}

func (i invocation) events() []string {
	var events []string
	for _, e := range i.trace {
		events = append(events, e.Event)
	}
	return events
}

func (i invocation) result(t *testing.T, name string) extensiontests.ExtensionTestResult {
	t.Helper()
	for _, r := range i.results {
		if r.Name == name {
			return r
		}
	}
	t.Fatalf("no result for %q in %v", name, i.results)
	return extensiontests.ExtensionTestResult{}
}

// execute runs the example binary, with the group trace enabled, and parses its JSONL results.
func execute(t *testing.T, env []string, args ...string) invocation {
	t.Helper()
	return executeBinary(t, binary, env, args...)
}

func executeBinary(t *testing.T, path string, env []string, args ...string) invocation {
	t.Helper()
	traceFile := filepath.Join(t.TempDir(), "trace.jsonl")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, append(args, "-o", "jsonl")...)
	cmd.Env = append(append(os.Environ(), "OTE_GROUP_TRACE="+traceFile), env...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	require.NoError(t, cmd.Start())
	inv := invocation{pid: cmd.Process.Pid}
	if err := cmd.Wait(); err != nil {
		var exitErr *exec.ExitError
		require.True(t, errors.As(err, &exitErr), "unexpected error: %v", err)
		inv.exit = exitErr.ExitCode()
	}
	inv.stderr = stderr.String()

	scanner := bufio.NewScanner(&stdout)
	scanner.Buffer(nil, 16<<20)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var res extensiontests.ExtensionTestResult
		if json.Unmarshal([]byte(line), &res) == nil && res.Name != "" {
			inv.results = append(inv.results, res)
		}
	}
	if data, err := os.ReadFile(traceFile); err == nil {
		scanner := bufio.NewScanner(bytes.NewReader(data))
		for scanner.Scan() {
			var e traceEntry
			require.NoError(t, json.Unmarshal(scanner.Bytes(), &e))
			inv.trace = append(inv.trace, e)
		}
	}
	return inv
}

func TestRunSuiteDispatchesGroupToOneChild(t *testing.T) {
	for _, suite := range []string{"example/ordered-group", "example/ordered-group-and-singleton"} {
		t.Run(suite, func(t *testing.T) {
			inv := execute(t, nil, "run-suite", suite)
			assert.Zero(t, inv.exit, inv.stderr)

			// One setup and teardown, members in definition order.
			assert.Equal(t, []string{"setup", "step 1", "step 2", "teardown"}, inv.events())

			// The group ran in one child process that is not the controller.
			pid := inv.trace[0].PID
			for _, e := range inv.trace {
				assert.Equal(t, pid, e.PID, "all group events come from one process")
				assert.Equal(t, inv.pid, e.PPID, "the child is started by the controller")
				assert.Equal(t, "set-by-spawn-hook", e.Env, "the child sees the spawn hook environment")
				assert.Contains(t, e.Args, "--require-group")
			}
			assert.NotEqual(t, inv.pid, pid)

			// BeforeSpawn set 10m on each member; the child budget is their sum.
			assert.Contains(t, inv.trace[0].Args, "--timeout=20m0s")

			assert.Equal(t, extensiontests.ResultPassed, inv.result(t, step1).Result)
			assert.Equal(t, extensiontests.ResultPassed, inv.result(t, step2).Result)
			if strings.HasSuffix(suite, "singleton") {
				assert.Equal(t, extensiontests.ResultPassed, inv.result(t, singleton).Result)
				assert.Len(t, inv.results, 3)
			} else {
				assert.Len(t, inv.results, 2)
			}
		})
	}
}

func TestRunSuiteSkipsMembersAfterFailure(t *testing.T) {
	inv := execute(t, []string{"OTE_GROUP_FAIL_STEP1=1"}, "run-suite", "example/ordered-group")
	assert.Equal(t, 1, inv.exit)
	assert.Equal(t, extensiontests.ResultFailed, inv.result(t, step1).Result)
	assert.Equal(t, extensiontests.ResultSkipped, inv.result(t, step2).Result)
	assert.Equal(t, []string{"setup", "step 1", "teardown"}, inv.events(), "AfterAll still runs")
}

func TestRunSuiteChildExitsWithoutReportingMembers(t *testing.T) {
	inv := execute(t, []string{"OTE_GROUP_EXIT_IN_STEP2=1"}, "run-suite", "example/ordered-group")
	assert.Equal(t, 1, inv.exit)
	require.Len(t, inv.results, 2)
	for _, name := range []string{step1, step2} {
		res := inv.result(t, name)
		assert.Equal(t, extensiontests.ResultFailed, res.Result)
		assert.Contains(t, res.Error, "no result for the test")
	}
}

func TestRunTestRequireGroup(t *testing.T) {
	t.Run("members run in definition order whatever the request order, results are named as requested", func(t *testing.T) {
		inv := execute(t, nil, "run-test", "--require-group", "-n", step2, "-n", step1)
		assert.Zero(t, inv.exit, inv.stderr)
		assert.Equal(t, []string{"setup", "step 1", "step 2", "teardown"}, inv.events())
		require.Len(t, inv.results, 2)
		assert.Equal(t, []string{step2, step1}, []string{inv.results[0].Name, inv.results[1].Name})
		assert.Equal(t, inv.pid, inv.trace[0].PID, "the child itself runs the group, without spawning")
	})

	t.Run("a failing first member skips the next one", func(t *testing.T) {
		inv := execute(t, []string{"OTE_GROUP_FAIL_STEP1=1"}, "run-test", "--require-group", "-n", step2, "-n", step1)
		assert.Equal(t, 1, inv.exit)
		assert.Equal(t, extensiontests.ResultFailed, inv.result(t, step1).Result)
		assert.Equal(t, extensiontests.ResultSkipped, inv.result(t, step2).Result)
	})

	for name, names := range map[string][]string{
		"a single name":               {step1},
		"a repeated name":             {step1, step1},
		"a test outside of the group": {step1, singleton},
		"a name that does not exist":  {step1, "no such test"},
	} {
		t.Run("rejects "+name+" before running anything", func(t *testing.T) {
			args := []string{"run-test", "--require-group"}
			for _, n := range names {
				args = append(args, "-n", n)
			}
			inv := execute(t, nil, args...)
			assert.NotZero(t, inv.exit)
			assert.Empty(t, inv.trace, "no setup ran")
			assert.Empty(t, inv.results)
		})
	}
}

func TestRunTestWithoutRequireGroup(t *testing.T) {
	// Without --require-group, run-test is a controller like run-suite: a group is always dispatched to
	// one child, so there is a single way for members to run together.
	t.Run("several names of one group are dispatched together to one child", func(t *testing.T) {
		inv := execute(t, nil, "run-test", "-n", step1, "-n", step2)
		assert.Zero(t, inv.exit, inv.stderr)
		assert.Equal(t, []string{"setup", "step 1", "step 2", "teardown"}, inv.events())
		assert.NotEqual(t, inv.pid, inv.trace[0].PID)
	})

	t.Run("a mixed selection dispatches the group to a child", func(t *testing.T) {
		inv := execute(t, nil, "run-test", "-n", step1, "-n", singleton, "-n", step2)
		assert.Zero(t, inv.exit, inv.stderr)
		assert.Equal(t, []string{"setup", "step 1", "step 2", "teardown"}, inv.events())
		assert.NotEqual(t, inv.pid, inv.trace[0].PID)
	})

	t.Run("a single member runs on its own", func(t *testing.T) {
		inv := execute(t, nil, "run-test", step2)
		assert.Zero(t, inv.exit, inv.stderr)
		assert.Equal(t, []string{"setup", "step 2", "teardown"}, inv.events())
	})
}

func TestListAdvertisesGroup(t *testing.T) {
	cmd := exec.Command(binary, "list", "-o", "jsonl")
	out, err := cmd.Output()
	require.NoError(t, err)

	groups := map[string]*extensiontests.Group{}
	scanner := bufio.NewScanner(bytes.NewReader(out))
	scanner.Buffer(nil, 16<<20)
	for scanner.Scan() {
		if len(bytes.TrimSpace(scanner.Bytes())) == 0 {
			continue
		}
		var spec extensiontests.ExtensionTestSpec
		require.NoError(t, json.Unmarshal(scanner.Bytes(), &spec), "line: %s", scanner.Bytes())
		if spec.Group != nil {
			groups[spec.Name] = spec.Group
		}
	}
	require.Len(t, groups, 2)
	assert.Equal(t, groups[step1].ID, groups[step2].ID)
	assert.NotEmpty(t, groups[step1].ID)
	assert.Equal(t, "[sig-testing] openshift-tests-extension ordered group", groups[step1].Name)
	assert.Equal(t, "ordered", groups[step1].Kind)
	assert.False(t, groups[step1].Runnable(), "a decoded group has no runner")
}

func TestRunTestGroupHonorsDeadline(t *testing.T) {
	inv := execute(t, []string{"OTE_GROUP_WAIT_FOR_TIMEOUT=1"}, "run-test", "--timeout=500ms", "--require-group", "-n", step1, "-n", step2)
	require.Equal(t, 1, inv.exit, inv.stderr)
	// Step 1 is interrupted by the suite deadline; Ginkgo then skips step 2 like after any failure.
	res := inv.result(t, step1)
	require.Equal(t, extensiontests.ResultFailed, res.Result)
	require.Contains(t, res.Error, "A suite timeout occurred")
	require.Equal(t, extensiontests.ResultSkipped, inv.result(t, step2).Result)
}
