package example

import (
	"encoding/json"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
)

// The group below records what happens to it, so that acceptance tests can check how it was run. Nothing
// is recorded unless OTE_GROUP_TRACE names a file.
//
// Knobs:
//
//	OTE_GROUP_FAIL_STEP1=1     step 1 fails, so Ginkgo skips step 2
//	OTE_GROUP_EXIT_IN_STEP2=1  the process dies in step 2 without reporting anything
const groupTraceEnv = "OTE_GROUP_TRACE"

type traceEntry struct {
	Event string   `json:"event"`
	PID   int      `json:"pid"`
	PPID  int      `json:"ppid"`
	Env   string   `json:"env"`
	Args  []string `json:"args"`
}

func trace(event string) {
	path := os.Getenv(groupTraceEnv)
	if path == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		panic(err)
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		panic(err)
	}
	defer f.Close()
	entry := traceEntry{Event: event, PID: os.Getpid(), PPID: os.Getppid(), Env: os.Getenv("OTE_GROUP_ENV"), Args: os.Args}
	if err := json.NewEncoder(f).Encode(entry); err != nil {
		panic(err)
	}
}

var _ = Describe("[sig-testing] openshift-tests-extension ordered group", OrderedGroup(), func() {
	BeforeAll(func() { trace("setup") })

	It("step 1", func(ctx SpecContext) {
		trace("step 1")
		if os.Getenv("OTE_GROUP_WAIT_FOR_TIMEOUT") == "1" {
			<-ctx.Done()
		}
		if os.Getenv("OTE_GROUP_FAIL_STEP1") == "1" {
			Fail("step 1 failed on purpose")
		}
	})

	It("step 2", func() {
		trace("step 2")
		if os.Getenv("OTE_GROUP_EXIT_IN_STEP2") == "1" {
			os.Exit(3)
		}
	})
	AfterAll(func() { trace("teardown") })
})
