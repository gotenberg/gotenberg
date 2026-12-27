# Contributing to Gotenberg

Gotenberg is a Docker-based API for converting documents to PDF. Two rules override everything else:

- **Backward compatibility.** Never rename or remove CLI flags, environment variables, API form fields, or HTTP endpoints without discussion.
- **Defensive programming.** Assume input is malformed, handle errors explicitly, never panic.

## Toolchain

- Module: `github.com/gotenberg/gotenberg/v9`
- Go: see version in `go.mod`
- Docker
- Node.js (see `.node-version`), for Prettier linting
- golangci-lint: the Makefile runs golangci-lint at a pinned version through `go run`, never the copy on your `PATH`.

## Before you start

For non-trivial changes, open an issue or a draft PR first. Describe what needs to change, the proposed solution (files to modify, interface changes, form fields), and which integration test tags are affected.

One thing per PR. Keep features, bug fixes, and refactoring in separate PRs.

When adding a feature or route, write the Gherkin scenario before the Go code, and plan to update the Bruno collection (`.bruno/`) and the OpenAPI description if a route changes.

## Project layout

```
cmd/gotenberg/       -> Entry point only (wiring/startup). No business logic.
pkg/gotenberg/       -> Core module system, interfaces, utilities, mocks.
pkg/modules/         -> Feature modules (api, chromium, libreoffice, pdf, etc.).
pkg/standard/        -> Wires all standard modules together via imports.
test/integration/    -> Gherkin feature files + Go test infrastructure.
test/corpus/         -> Release QA corpus: realistic documents, one feature file per engine.
build/               -> Dockerfile, fonts, Chromium config.
.bruno/              -> Bruno API collection (mirrors every route).
```

Key interfaces live in `pkg/gotenberg/`: `Module`, `Provisioner`, `Validator`, `Debuggable`. Every module implements `Descriptor()` and self-registers via `init()`.

## Setup and Makefile

All build and verification tasks go through the Makefile. Do not run `go` commands directly unless debugging a specific package.

| Command                 | Purpose                                          | When to use                                                              |
| ----------------------- | ------------------------------------------------ | ------------------------------------------------------------------------ |
| `make help`             | Show the available commands                      | To discover targets                                                      |
| `make build`            | Build the Gotenberg Docker image                 | Before integration tests or manual testing                               |
| `make fmt`              | Format Go code and tidy the dependencies         | Before committing                                                        |
| `make prettify`         | Format non-Go files (Markdown, YAML, JSON)       | Before committing                                                        |
| `make lint`             | Lint Go code (zero warnings permitted)           | Before committing                                                        |
| `make lint-prettier`    | Lint non-Go files                                | Before committing                                                        |
| `make lint-todo`        | Find TODOs in Go code                            | Before committing                                                        |
| `make test-unit`        | Run unit tests                                   | Before committing                                                        |
| `make test-integration` | Run all integration tests (40 min timeout)       | Before committing                                                        |
| `make test-corpus`      | Run the release QA corpus (40 min timeout)       | When a change can alter how real documents come out                      |
| `make godoc`            | Serve GoDoc at `localhost:6060`                  | To verify documentation                                                  |
| `make run`              | Run a Gotenberg container via `docker compose`   | Manual testing. Flags configured via Makefile variables and compose.yaml |
| `make telemetry`        | Start an OpenTelemetry collector and OpenObserve | When testing telemetry locally                                           |
| `make down`             | Stop all compose containers                      | After manual testing                                                     |

Run only the integration test tag(s) relevant to your change rather than the full suite:

```bash
make test-integration TAGS=health
make test-integration TAGS=chromium-convert-html
make test-integration TAGS="pdf-merge,pdf-split"
```

## Code conventions

### Module system

Gotenberg uses a self-registering module architecture inspired by CaddyServer. Each module lives in `pkg/modules/<name>/`, implements at minimum `gotenberg.Module` (`Descriptor()`), and self-registers via `init()`. Wiring happens through `pkg/standard/`.

Determine if a feature belongs in an existing module before creating a new one. Only create a new module for a genuinely separate concern.

The `cmd/gotenberg/` package is strictly for wiring and startup. No business logic.

### Backward compatibility

CLI flags, environment variables, API form fields, HTTP endpoints, and default values that alter existing behavior must not change without discussion. Register both the old and new names side by side, and deprecate the old one with `gotenberg.DeprecateFlag`: it warns at startup, for a flag as for its environment variable.

If a change violates backward compatibility, flag it as a breaking change in the PR description.

### Error handling

- Wrap every error with context: `fmt.Errorf("description: %w", err)`.
- Never swallow errors silently.
- Match errors with `errors.Is`, never `strings.Contains`.
- No panics in production code paths.
- Validate input defensively.

### Error messages

A message tells its reader what to do next. It states what failed, why when that is not obvious, and how to fix it when a fix exists. Internal errors (the wrapped `fmt.Errorf` chains that only reach logs) are exempt; keep them precise and technical.

For a client (HTTP response body):

- **Name the form field**, quote what arrived, and give the valid values: `form field 'angle' is invalid (got 'ninety', want an integer)`. In `stages`, name the stage and the option.
- **Show a valid value** when the syntax is not obvious, such as a short JSON example.
- **Refuse what has no effect.** Every route ends its form with `RejectUnknown`. A field it ignores answers 400 with the closest field, the route that takes it, or what replaced it. A field that only one engine takes goes in the lists of `pkg/modules/api/fieldhints.go`.
- **Say what arrived** when something is missing: `form file 'index.html' is required; the request has 'page.html'`.
- **Blame the right file.** When a stage reads several files, name the one that failed.
- **Name the setting** when the operator can lift the limit, through `gotenberg.FlagAndEnvVar`.
- Never return a bare `http.StatusText()`, a Go type, a `json:` error or a path of the container.
- Security and filtering errors stay generic. Don't reveal allow/deny lists or private-IP policy. Log the reason for the operator.

For an operator (startup, `Provision`, `Validate`):

- Name the flag and its environment variable, the value received and the values it takes: `invalid value '0s' for --api-timeout (API_TIMEOUT): give a duration above 0, such as 30s`.
- Stop at startup on a value that can't work. Warn about a setting that has no effect.

No hedging ("while others may have failed"). No raw `os.Stat` or exec output in the remedy.

### Warnings

A request that succeeds may still leave something out. The `Gotenberg-Warnings` header says so, through `Context.AddWarnings`:

```
Gotenberg-Warnings: missing-fonts: some fonts are not installed and others replace them; send failOnMissingFonts=true to get their names
```

- Each entry is a code, a colon and a message. Programs read the code: once released, it never changes. People read the message.
- A new code needs a message in `pkg/modules/api/warnings.go`. It says what happened, then what the client can do about it.
- A message is a fixed text: plain ASCII, without a comma, and without anything from the document. Details go to the logs.
- Warn only when the output differs from the input in a way the client can notice.

### Logging

Use `gotenberg.Logger(mod)` to get the module's slog logger during `Provision()`. All log calls must be context-aware: `logger.DebugContext(ctx, msg)`, `logger.InfoContext(ctx, msg)`, `logger.ErrorContext(ctx, msg)`. This propagates trace/span IDs into structured logs when OpenTelemetry is active.

The level says who has to act:

| Level   | When                                                                                                              |
| ------- | ----------------------------------------------------------------------------------------------------------------- |
| `error` | Gotenberg failed: a 5xx answer, a module that does not start                                                      |
| `warn`  | The client or the operator can fix it: a 4xx answer, a refused URL, a setting without effect, an engine restarted |
| `info`  | Normal life: startup, a request handled, a shutdown                                                               |
| `debug` | Steps that only help to investigate                                                                               |

- **Give the operator the same remedy as the client.** When an answer names a flag, the log record names it too.
- **Log what Gotenberg decides or repairs by itself**, such as the values of `auto` or a restart. Nothing else tells the operator.
- One record per event. Don't log an error that the caller also logs.
- Never log form values, passwords, tokens, or the query of a URL.

### Telemetry

External tool calls (Chromium, LibreOffice) must create OTEL spans with `trace.SpanKindClient` and `semconv.ServerAddress("toolname")`. HTTP calls (webhooks, downloads) wrap their client's transport with `gotenberg.NewTracingTransport`, which creates one HTTP client span per attempt, redacts its `url.full`, and injects the trace context. The span over the whole call, retries included, is `trace.SpanKindInternal` and carries the redacted URL as `url.full`. Errors and logs name an outbound URL through `gotenberg.RedactURL` too, since its query may hold a token, and the `*url.Error` of an HTTP client through `gotenberg.RedactURLError`. A success leaves the span status unset; a failure sets it to Error with an `error.type`, through `gotenberg.SetSpanStatus`. Use `gotenberg.Tracer()` and `gotenberg.Meter()` for traces and metrics.

Names follow the [OpenTelemetry naming guidelines](https://opentelemetry.io/docs/specs/semconv/general/naming/). Use a [standard attribute](https://opentelemetry.io/docs/specs/semconv/registry/attributes/) when one has the same meaning, such as `error.type` or `url.full`. Prefix every other metric, attribute and event with `gotenberg.`, keep namespaces singular, and put units in the instrument, not in the name.

### Limits and resources

Gotenberg protects its container by itself, and refuses a request last.

- **Fit the container by default.** A limit that depends on the machine has one flag, whose default `auto` follows the container's memory and CPU limits. A value the operator sets always wins. Log what `auto` resolved to at startup.
- **A limit fails when reached, and the operator can raise it.** Content past a limit is never left out or cut, with a warning or without: a client can't see what is missing. The answer gives the limit's value, and the flag and environment variable that raise it.
- **Few limits.** Before you add one, check that an existing limit doesn't already cover the work. The default is a value no ordinary document reaches.
- **Try the cheaper path first.** Before a route reaches a limit, it waits for a slot, converts in parts, then reduces a picture. A cheaper path still shows all the content.
- **The path depends on the document and the limits only.** Never on free memory, load or elapsed time: the same request gives the same PDF. Load decides when the work runs.
- **Change how, never what.** What a conversion reduces, or can't convert, it reports in the `Gotenberg-Warnings` header. Lossless paths come before lossy ones.
- **Answer with the right status.** 422 when the document itself is past a limit, so that the client does not retry it as is. 429 when the queue is full. 503 when the server ran out of time or memory, and a retry may succeed.
- **Bound what a request holds.** Every queue, buffer, download and client has a limit. Write uploads and intermediate files to disk, not to memory.
- **Measure it.** Test a limit in a container with a memory limit, at the lowest value it supports.

### Costs

Every request costs memory and CPU on someone's server. Prefer the cheapest path that gives the same PDF.

- Don't start an engine for work that Go code does. PDF work and the `/forms/convert` routes never start Chromium or LibreOffice.
- Read, write and copy files as streams. Never hold a whole upload or output in memory when a file does.
- Do the work once: parse a document once per request, and chain stages in one pass.
- Reuse what is costly to create, such as HTTP clients and engine processes. Close what a request opens.
- Work that runs in parallel takes its slots and memory from the shared limits, not from new ones. Open a PDF under the context `Processor.ShareMemory` returns: its objects then count in `--shared-max-memory`.
- State the cost in the pull request when a change adds one: time and peak memory, before and after, on the same documents.

### Import ordering

Enforced by `gci`: standard library, then third-party, then `github.com/gotenberg/gotenberg/v9`. Three groups separated by blank lines.

## Documentation conventions

### Tone

- Short, declarative sentences. Say what it does, then stop.
- Lead with the action. "Validates the input", not "This function validates the input".
- Active voice. "Gotenberg checks the input", not "The input is checked by Gotenberg".
- No em dashes. Use a period, colon, or comma.
- No "we" hedging. "Don't...", not "We do not recommend...".

### Godoc

Every exported identifier has a doc comment starting with its name, and every package a `doc.go` with a `// Package foo ...` comment. Reference identifiers with `[Name]` for pkg.go.dev links. Test, fuzz, benchmark and example functions are exempt.

```go
// Package api manages a LibreOffice instance, driven through lok, and
// converts documents to PDF with it.
package api
```

```go
// Callers pass the Pinned slice from [OutboundDecision] so that the dial
// targets exactly the IPs that [OutboundPolicy.Decide] resolved, preventing DNS
// rebinding between validation and connect.
```

### Code comments

- Explain _why_, not _what_.
- No numbered steps, no section separators, no comments that restate the code.
- Reference spec clauses where relevant (`// Per ISO 32000-2, Table 116...`).
- Mark debt with `// TODO: [context]`.

## Testing

### Unit tests

Table-driven tests in `*_test.go` files. Use the comprehensive mock implementations in `pkg/gotenberg/mocks.go` rather than rolling new ones.

### Integration tests

Gherkin (BDD) via Godog with `testcontainers-go` for Docker orchestration. Feature files live in `test/integration/features/`; step definitions live in `test/integration/scenario/`. Read `scenario.go` and `containers.go` before writing new tests.

`make build` is required before running integration tests. The full suite has a 40-minute timeout, so run only the tag(s) relevant to your change.

The release QA corpus is a separate suite, `make test-corpus`, that runs realistic documents with recorded facts; see `test/corpus/README.md`.

## OpenAPI description

[gotenberg.dev](https://github.com/gotenberg/gotenberg.dev) serves the OpenAPI description of every route at [gotenberg.dev/openapi.yaml](https://gotenberg.dev/openapi.yaml). It generates it from its reference data (`src/data/routes.json`, `src/data/stages.json`), so the spec and the docs say the same thing.

When a route, a form field, a header or a status changes:

1. Update the reference data in gotenberg.dev, next to this checkout.
2. Run `npm run sync:openapi` there to regenerate `static/openapi.yaml`.
3. Run `npm run check:api` there: it checks the data against this checkout, and the spec against the data.

## Pull requests

### Commits

[Conventional Commits](https://www.conventionalcommits.org/), title only: `<type>(<scope>): <description>`. No body, no trailers (no `Co-Authored-By`, no `Signed-off-by`).

Common types: `feat`, `fix`, `refactor`, `test`, `docs`, `chore`, `ci`, `build`. The scope names the area of the change.

Stage specific files. Never `git add -A` or `git add .`.

### Checklist

Before opening the PR, confirm:

- [ ] No backward-compatibility regression. See [Backward compatibility](#backward-compatibility).
- [ ] Code conventions met (error wrapping, logging, telemetry, import ordering, no panics, no business logic in `cmd/`). See [Code conventions](#code-conventions).
- [ ] Messages, warnings and logs tell the reader what to do. See [Error messages](#error-messages), [Warnings](#warnings) and [Logging](#logging).
- [ ] Limits and costs considered. See [Limits and resources](#limits-and-resources) and [Costs](#costs).
- [ ] Documentation conventions met (Godoc on every exported identifier, `doc.go` for new packages, tone). See [Documentation conventions](#documentation-conventions).
- [ ] `make fmt && make lint && make prettify && make lint-prettier` pass with zero warnings.
- [ ] `make test-unit` passes.
- [ ] Relevant `make test-integration TAGS=...` passes.
- [ ] Bruno collection and OpenAPI description updated if routes, form fields or headers were added or modified. See [OpenAPI description](#openapi-description).
- [ ] Third-party files added to the images ship with their license: `build/collect-licenses.sh` collects those of the Go modules, the others go in `build/licenses/`.

## Further reading

- [`test/integration/README.md`](test/integration/README.md) — Gherkin step reference, available tags, writing new tests.
- [`test/corpus/README.md`](test/corpus/README.md) — release QA corpus: realistic documents, their manifest, how to add a fixture.
- [`.bruno/README.md`](.bruno/README.md) — `.bru` file format, conventions, route update checklist.
