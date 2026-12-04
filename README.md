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

## Ginkgo fork

The Ginkgo integration in `pkg/ginkgo` uses APIs that exist only in
OpenShift's Ginkgo fork. A `replace` directive in this module's `go.mod`
doesn't apply to modules that depend on it, so your `go.mod` must
replace `github.com/onsi/ginkgo/v2` with a fork version at least as new
as the one in [go.mod](go.mod). Support for `g.OrderedGroup()` needs a
version that defines `types.TestSpec.OrderedContainer` (with
`MarkedOrderedGroup`) and `Suite.RunSpecGroup`.

![Sequence diagram](docs/sequence.png)
