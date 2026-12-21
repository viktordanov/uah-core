# uah-core

uah-core is the agent runtime under [uah](https://github.com/viktordanov/uah).
It runs a model and its tools as one event loop in which every tool call is
asynchronous and durable:

- **Coordinator.** Persists accepted inputs, runs LLM turns, translates tool
  calls into operations, and wakes the model when results arrive. While calls
  run, the model keeps working.
- **Durable operations.** Tool calls become serializable, versioned operations
  that an operation manager runs and that survive a crash or a resume.
- **Session store.** Append-only, versioned session files that can be resumed
  and forked. Hosts with a durable summary can use
  `localfile.Store.SaveCheckpoint` to atomically save a versioned prefix
  keyed to that summary. `ReadCheckpoint` verifies the session, file
  identity, prefix digest and checksum, then replays only complete tail
  records. Both files must be regular files. On Unix the store refuses
  symlinks at either filename. A checkpoint over 8 MiB, a damaged
  checkpoint or an oversized projection falls back to ordinary replay.
  On any miss, use `Resume`. The session log remains authoritative.
  Hold the session lock across a write. A subsequent `Resume` invalidates
  earlier append positions. Hosts with their own sync policy can use
  `localfile.NewLogEncoder` to write the same records into a buffer or
  staged file and `localfile.CommittedSize` to locate the last complete
  line. The host validates, flushes and publishes the records. Discard
  staged output after an encoding error.
  When recording a new model response, the coordinator omits the
  `Usage.Raw.attribution.items` map from both the session and its event
  stream. This map can repeat every item in context on every turn.
  Token counts, tool estimates in `attribution.request_fields` and other
  provider fields survive. Direct client responses and old records keep
  the original data.
- **Checkpoint recovery.** `coordinator.Dependencies.RequestContext` can
  capture a request's durable cursor before dispatch. `coordinator.Reconstruct`
  renders the recorded prefix without submitting work. Pass its projected
  `Recovery` and the store's outstanding operations to the new coordinator.
  A completed tool status takes effect even if a crash interrupts the
  following operation marker. If translating a call can trigger side
  effects before its first status, set `Dependencies.UnrecordedCallError`
  and persist the response before starting those effects. Recovery then
  records this error for each restored call without a status, even one
  that never started. By default the coordinator schedules such calls.
  The standalone runner enables the conservative behavior. It also calls
  `operation.RecoverShell` on restored shell operations before dispatch.
  It saves an unknown outcome when the process may already have started.
  Captured output and terminal results remain usable. The coordinator
  keeps the first terminal result until the entire call finishes, then
  releases the operation data. A tool needs its own durable receipt to
  distinguish a lost acknowledgement from a call that never ran.
- **Responses client.** One client for the OpenAI Responses API and compatible
  providers (OpenAI, the ChatGPT Codex backend, OpenRouter, Fireworks, Ollama).
  `provider.All` supplies endpoint defaults and features to both hosts.
  `clients.DefaultProviders` remains available to existing callers.
  `clients.ResponsesConfig` and `clients.OpenResponses` share request
  settings and usage conversion. Hosts supply their transport and login
  policy. Add an ordinary key-based Responses endpoint in
  [the catalog](harness/llm/provider/catalog.go), then check both hosts.
  Use the [OpenAPI update workflow](third_party/openai-openapi/README.md)
  to check upstream schema changes in an isolated copy.
  Keep provider-specific behavior in a client and test it separately.
  The client encodes selected input variants directly and supports custom tools
  with free-form input. An optional `responsesapi.InputCache` shares a
  previous request prefix across clients. It keeps up to 24 MiB of
  encoded input and 16,384 fixed-size keys. `Clear` drops the cache's
  references. HTTP retries read the same immutable parts independently
  using `primitives.RemoteClient.SendRequestWithBody`. A trace takes a
  contiguous copy of the exact request. Middleware can still replace the body.
- **Client tool search.** A host that opts in offers `llm.ToolSearch` as
  `tool_search`. It selects permitted functions from its own catalog for
  each completed client search and returns one `llm.ToolResultTool` per
  match, with a JSON-encoded `llm.Tool` as the value. The Responses adapter
  sends those definitions in the result. Server-executed searches stay on
  the provider. Use `llm.InputForTools` when a summary or another consumer
  needs the history without discovery exchanges. Actual function calls and
  results stay in the conversation.
- **Responses WebSocket.** `responsesapi.WebSocketTransport` is an
  `http.RoundTripper` for the client that sends each request over one
  WebSocket, as Codex does with the ChatGPT backend, and answers with the
  server's events as an SSE stream. A request that extends the last one,
  with the same fields and the last input and output first, sends only its
  new input with `previous_response_id`. The connection holds ordinary
  input items by reference while the conversation is active.
  For requests over 24 MiB or 16,384 items it stores a SHA-256 digest of
  the length-prefixed input and the item count instead. Call
  `ReleaseIdleInput` to use the same compact form between runs while
  preserving the connection. Clear any shared `InputCache` separately.
  If the released request had at least 1 MiB of input and a cache key
  for every item, the release also leaves that `InputCache` a one-shot
  hint: digests of the item keys and of the bytes the connection saw,
  with no item bytes. The next request through the cache takes the hint.
  When its first items match, it encodes only the new items and continues
  the response. HTTP, a retry on a new connection and a trace encode the
  skipped prefix again. A mismatch or a smaller request uses ordinary
  caching, and the request after a hit fills the cache again. `Clear`
  leaves the hint in place.
  The request fields and response items are compared separately.
  Any other request, the first on a
  new connection, and one after a response that did not complete send the
  whole input. A request while another is in flight goes over HTTP, and so
  does every request after a 426 to the upgrade or three WebSocket failures
  in a row.
- **Developer messages.** An `inbox.InputDeveloper` input is the harness's
  own message, such as context it prepares for a session. It is recorded,
  resumed, and forked like a user message and goes to the model as a
  `developer` role message, but it does not request a model response: it goes
  with the next request.
- **Effort updates.** `coordinator.Dependencies.EffortUpdate` can set a
  turn's reasoning effort with a Codex-style `configuration_update` input
  item (`llm.ItemConfigurationUpdate`) instead of the request's effort, so
  the request keeps its effort and the provider's prompt cache. The turn
  records the effort, so the update is resumed and forked with the history.
  `llm.Request.WithoutConfigurationUpdates` gives the request for a model
  that does not take the item, and `llm.Request.Effort` the effort the
  model reasons at.
- **Continuing when idle.** `coordinator.Dependencies.Continue` is asked
  for more input when a run with a stop-when-idle control goes idle, before
  it stops. The inputs it returns are recorded and handled as inbox inputs,
  and the run goes on; none lets it stop. A hard stop never asks.
- **Wake policy.** `coordinator.WakePolicy` can hold a turn's results so the
  model wakes once with all of them, and opens a valve with the output so far
  of a call that runs past the hold. `CallHold` gives a call a hold of its own, such as a
  wait that blocks until a job ends, with no heartbeats until it passes.

## Source map

See [Contributing](CONTRIBUTING.md) for tests, benchmarks and maintenance. [AGENTS.md](AGENTS.md) gives agents the same starting points.

- `harness/` contains the [runtime components](#components) and the [coordinator loop](harness/coordinator/loop.go).
- [cmd/uah-core-runner](cmd/uah-core-runner/): a headless runner that executes
  one request and writes the session as JSONL.
- [run/](run/): the uagent supervisor, event types, locks, run records and
  [stream format](run/stream/). Import `github.com/viktordanov/uah-core/run/harness`
  to provide your own backend.
- [cmd/uagent](cmd/uagent/main.go): run a task with the supervisor. Install both
  commands with `go install ./cmd/...` from this checkout.

## Origins

The supervisor under [run/](run/) comes from uagent and retains its [Apache 2.0 license](run/LICENSE) and [notice](run/NOTICE).

uah-core started from
[unreal-agent](https://github.com/unreallabsai/unreal-agent) v0.2.0 (MIT,
Copyright (c) 2026 Unreal Labs), whose license and notice it keeps, and has
gone its own way since: request encoding and resume performance, custom tools
with free-form input, developer-role inputs, text verbosity, effort changes
that keep the prompt cache, and the wake policy. It is developed on its own
and does not follow unreal-agent.

## Glossary

- **Input**: an event with a caller-supplied globally unique ID that remains
  stable across redeliveries.
- **Inbox**: session-scoped, in-memory deduplication of external (user),
  developer, control, and crash inputs.
- **Session**: append-only persisted history that can be forked.
- **LLM turn**: the coordinator-managed sequence around one logical LLM request.
- **Tool**: a capability described by a schema and bound to a translator.
- **Tool call**: a model-produced request to use a tool.
- **Tool translator**: validates a tool call and translates it into one or more
  operations. It runs synchronously on the coordinator's event loop and must not
  perform I/O or suspend the loop.
- **Tool call status**: the translation outcome: a validation error or references
  to submitted operations. Operation execution state is tracked separately;
  the translator formats these into a model-facing result.
- **Operation**: a serializable description of work produced by a tool translator
  for asynchronous execution. Implementations are encouraged to use the available
  [primitives](harness/primitives/primitive_dispatch.go).

## Components

| Component | Responsibility |
| --- | --- |
| Session inbox | Volatile, session-scoped input idempotency. |
| Coordinator | Persist accepted inputs, run LLM turns, resolve tool translators through the registry, and dispatch committed operations. |
| Session store | Persist canonical session history and operation state; support recovery and forks; atomically record tool-call status with operations. |
| Context builder | Statefully assemble model input in memory. Return the model input together with a record of anything omitted, truncated, or compacted. Perform no I/O and accept no persistence dependencies. |
| LLM Adapter | Send prepared model input to a provider and return a normalized completed response. Own authentication, cancellation, and provider errors. |
| Tool registry | Own the fixed Bash, ViewImage, and skill-use definitions and their translators; expose the host-selected set. |
| Tool translator | Validate a tool call and produce its status and operations. Format a recorded call status and prepared operation output into model results. Perform no I/O. |
| Operation manager | Actor runtime for durable operations. The local implementation is swappable. |

## Extending the harness

Runtime components are composable, and alternative implementations of their interfaces are encouraged.

We intend to preserve these invariants:

- Session-store items are serializable, and the storage format is versioned.
- We'll do our best to maintain backwards compatibility for sessions.
  An unsupported session version will always cause an explicit error on resume.
- Operations are versioned and always serializable.

For example, a proxy operations manager can send serialized operations to a
local operations manager running in a process inside a remote sandbox, allowing
tools to execute there.
