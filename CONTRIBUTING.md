# Contributing to uah-core

Questions, feature requests and bug reports are welcome. Run the commands below from the module root.

1. [Choose a check](#choose-a-check)
2. [Measure a change](#measure-a-change)
3. [Providers and bindings](#providers-and-bindings)
4. [Before a pull request](#before-a-pull-request)

## Choose a check

The [supervisor](run/README.md) starts the [runner](cmd/uah-core-runner/README.md) or an in-process backend. The [coordinator](harness/coordinator/loop.go) persists input, builds a model request and dispatches operations. Recovery reads the same session log. See the [component contracts](README.md#components).

| When changing | Start with | What to check |
| --- | --- | --- |
| Session records or checkpoints | [File store](harness/sessionstore/localfile/checkpoint.go) and [recovery tests](harness/coordinator/checkpoint_recovery_test.go) | Reopen with a valid checkpoint and with full replay. Compare outstanding work and the next request. |
| Tool translation or execution | [Tool registry](harness/tool/) and [operations](harness/operation/) | A restored call keeps its original result. Interrupting a command must never silently repeat a side effect. |
| Model input or transport | [Responses client](harness/llm/responsesapi/) and [wire tests](cmd/internal/agentrunner/provider_contract_test.go) | Inspect what the local server receives, including a fallback from WebSocket to HTTP. |
| Locks, run records or event delivery | [Supervisor](run/harness/) and [stream contract](run/stream/README.md) | Compare decoded events and check the [fixtures and golden files](run/testing/README.md#golden-files). |

This example checks a storage change through recovery in the coordinator and supervisor.

```sh
go test -count=1 -run 'Checkpoint|Restore|Resume' ./harness/sessionstore/localfile ./harness/coordinator ./run/harness
```

## Measure a change

Pick the package that owns the cost. Run the same command on the base and candidate with the same Go version, machine and inputs. Compare elapsed time, bytes and allocations per operation across several runs.

| Cost | Package | Benchmark filter |
| --- | --- | --- |
| Resume, read uncached history, publish history | `./harness/sessionstore/localfile` | `ResumeRunStart\|UncachedHistory\|PublishHistory` |
| Request encoding, history and fallback | `./harness/llm/responsesapi` | `RequestBody\|Respond\|WebSocketFrame` |
| Streaming events | `./harness/primitives` | `RemoteSSEFramer` |
| Shell output | `./harness/operation` | `DecodeShellCapture` |
| Supervisor scans, decoding and disk use | `./run/harness` | `CheckpointGroups\|LiveOperationGroups\|Decode\|ReadEvents\|DirSize` |

```sh
go test -run '^$' -bench 'ResumeRunStart|UncachedHistory|PublishHistory' -benchmem -count=5 ./harness/sessionstore/localfile
```

For a transport change, compare the same number of appends on both revisions. `websocket-idle` releases input before every follow-up. `websocket-burst` releases it once before a chain of active requests. `websocket-append` keeps the cache warm. Run the burst at both one and 64 iterations to catch work deferred to later calls.

```sh
go test ./harness/llm/responsesapi -run '^$' -bench '^BenchmarkRespondHistory$/^turns=1000$/^websocket-(idle|burst|append)$' -benchtime=64x -benchmem -count=3
```

For a quick smoke test, replace `-count=5` with `-benchtime=1x`. For changes that affect many running agents, also [compare concurrent UAH processes](https://github.com/viktordanov/uah/blob/main/tools/perf/README.md#compare-concurrent-processes). A buffer that saves allocations can still increase idle memory.

## Providers and bindings

For a compatible Responses endpoint, start with the [provider catalog](harness/llm/provider/catalog.go). Check both the defaults and requests from the standalone runner.

```sh
go test -count=1 ./harness/llm/provider ./harness/llm/responsesapi ./cmd/internal/agentrunner
```

For schema changes, follow the [OpenAPI workflow](third_party/openai-openapi/README.md). `make openai-check` verifies the pinned schema and generated Go types. Check a candidate revision in a temporary copy before updating the pin.

UAH maintains its [model catalog](https://github.com/viktordanov/uah/blob/main/internal/models/README.md#refresh-the-bundled-catalog) separately. From a UAH checkout that resolves the candidate core, check the selected module and run the [embedded client comparison](https://github.com/viktordanov/uah/blob/main/internal/engine/embedded/clients_test.go).

```sh
go list -m github.com/viktordanov/uah-core
go test -count=1 -run '^TestClients_MatchTheRunner$' ./internal/engine/embedded
```

## Before a pull request

Run `make test check build` for race tests, vet, formatting checks and both binaries. [CI](.github/workflows/ci.yml) also checks generation on Linux, fuzzes the runner and coordinator, and exercises the Docker image.

For a release, the [archive workflow](.github/workflows/release.yml) packages both commands. Follow the [UAH release order](https://github.com/viktordanov/uah/blob/main/docs/releasing.md#1-release-changed-libraries) to test the published library in the application.
