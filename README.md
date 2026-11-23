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

![Sequence diagram](docs/sequence.png)
