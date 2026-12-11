# openshift-tests-extension

openshift-tests-extension is a framework that allows external
repositories to contribute tests to openshift-tests' suites with
extension binaries. It provides a standardized interface for test
discovery, execution, and result aggregation, allowing decentralized
test contributions while maintaining centralized orchestration.

It is part of the implementation for [this
enhancement](https://github.com/openshift/enhancements/pull/1676).

See [cmd/example-tests](cmd/example-tests/main.go) for an example of
how to integrate this with your project.

### Resolving mirrored test images

Register the original image with `RegisterImage`. When constructing a pod or
other workload in your test, resolve its pullspec using OTE's `pkg/images`:

```go
import "github.com/openshift-eng/openshift-tests-extension/pkg/images"

// In the test body:
container.Image = images.LocationFor("quay.io/example/test-tool:v1")
```

`run-test` and `run-suite` accept `--mirrored-images <file>` (OTE API v1.2).
The file is a JSON object, for example:

```json
{"quay.io/example/test-tool:v1": "registry.example.com/tests:tool-v1"}
```

Without a matching entry or a mapping file, `LocationFor` returns the original
pullspec. An unreadable or malformed file fails the command before tests run.

## Ginkgo fork

The Ginkgo integration in `pkg/ginkgo` uses APIs that exist only in
OpenShift's Ginkgo fork. A `replace` directive in this module's `go.mod`
doesn't apply to modules that depend on it, so your `go.mod` must
replace `github.com/onsi/ginkgo/v2` with a fork version at least as new
as the one in [go.mod](go.mod). Support for `g.OrderedGroup()` needs a
version that defines `types.TestSpec.OrderedContainer` (with
`MarkedOrderedGroup`), `TestSpec.LeafNodeLocation` and `Suite.RunSpecGroup`.

## Groups of tests

Specs that must run together in one process, sharing state, can be put in a *group*
(`ExtensionTestSpec.Group`, advertised as `"group":{"id","name","kind"}` in `list -o jsonl`).
With Ginkgo, decorate the outermost container with `g.OrderedGroup()`: it implies `Ordered`, so
`BeforeAll`/`AfterAll` run once and the specs run in definition order.

How a group is run depends on the invocation:

| Invocation | What happens |
|---|---|
| `run-suite`, `ExtensionTestSpecs.Run` | Plans the selection into units. The selected members of a group (two or more) form one unit that is dispatched to a single child (`run-test --require-group`), even when the group is the whole selection. Other specs run as before. |
| `run-test --require-group -n A -n B` | Used by parents. Validates that the names are distinct members of one runnable group, then runs them in this process with the group's runner. |
| `run-test -n A -n B` | Several names of one group run in this process; any other selection is planned like `run-suite`. |

A parent that doesn't know groups (an older openshift-tests) ignores the `group` field and runs the
members one by one, so a group that relies on shared state needs a group-aware parent.

The scheduling building blocks (units, requirement merging, the first-fit `ResourceScheduler` and the
worker loop) live in `pkg/execution`, which only depends on the standard library.

![Sequence diagram](docs/sequence.png)
