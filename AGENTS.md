# Working on uah-core

The [runtime](README.md#components) runs model turns and durable operations. The [supervisor](run/README.md) manages a run, its session lock and its events. The standalone runner and the embedded UAH host share the library.

| Task | Start here |
| --- | --- |
| Trace a change or choose a test | [Code and checks](CONTRIBUTING.md#choose-a-check) |
| Measure replay, transport or supervisor costs | [Benchmarks](CONTRIBUTING.md#measure-a-change) |
| Change a provider or the OpenAI schema | [Providers and bindings](CONTRIBUTING.md#providers-and-bindings) |
| Verify the build and documentation | [Before a pull request](CONTRIBUTING.md#before-a-pull-request) |

Use temporary sessions and the [runner fixtures](run/testing/README.md) for experiments. Keep saved sessions readable and check recovery before changing the log or replay order.
