# AGENTS.md

`basi` is a Go CLI that runs browser automation via a plain-text `.basi` DSL by wrapping Playwright (mxschmitt/playwright-go). Module: `github.com/zikani03/basi`, Go 1.24.

## Commands

```sh
# Build (via Taskfile; injects git-describe version into basi.Version)
task build                 # clean + go build -ldflags="-X 'basi.Version=$(git describe --tags --candidates 1)'" -o build/basi ./cmd/
task install-local         # build then cp to $HOME/bin/basi

# Vet — MUST use these flags; defaults produce false positives (see below)
go vet -structtag=false -composites=false ./...

# Tests
go test ./ ./core/...      # parser + core tests; no browser needed
go test ./playwright/...   # browser tests; require Playwright browsers installed first:
go run github.com/mxschmitt/playwright-go/cmd/playwright install --with-deps

# CLI subcommands (after build)
basi run <file.basi|file.yaml> [-u URL] [--headless] [--browser firefox]
basi test <file.basi>      # syntax check only (DebugParse, prints parsed AST via repr)
```

- The Taskfile has no lint or test task; CI (`.github/workflows/ci.yaml`) runs `go build ./...`, the vet command above, then `go test ./ ./core/...`.
- CI splits tests: parser/core tests are a required job; `./playwright/...` runs in a separate `continue-on-error: true` job (browser tests hit external sites and can be flaky).
- **Vet flags are required**: the participle grammar DSL lives in struct tags (structtag false-positives) and the lexer uses unkeyed struct literals (composites false-positives). Plain `go vet ./...` fails.

### Version flag gotcha

`cmd/main.go` hardcodes `var version string = "0.7.0"` for `basi --version`, while the Taskfile ldflags target `basi.Version` in the root library package. `basi --version` therefore does not reflect git tags; the library variable is the injected one.

## Architecture

```
cmd/            kong CLI: run, test, rundoc (experimental docgen), generate-playwright
lib.go          root package `basi`: the .basi DSL parser (participle) + Extends resolution
actors.go       root package: multi-actor scenario compile + validation
core/           execution/reporting types (adapted from OVH venom), progress emitters
playwright/     the Executor: translates parsed actions into playwright-go calls;
                multi-actor runner (actors.go) and signal bus (bus.go)
internal/experimental/   docgen, playwrightgen (unstable, .basi -> docs / JS codegen)
website/        mkdocs docs site (Python/uv: mkdocs + mkdocs-material)
skills/basi/    a SKILL.md for agent-facing .basi authoring
docs/           design specs incl. basi-multi-actor-spec.md and docs/specs/
```

### Control flow (run)

1. `cmd/run.go` reads the file, calls `basi.Parse`, then `basi.ResolveExtends` for frontmatter inheritance.
2. Parsed actions become `playwright.ExecutorAction`s (one per DSL line); an `Executor` gets URL/Browser/Headless from frontmatter or flags (flags only win via `cmp.Or`, frontmatter takes priority).
3. `playwright.Executor.Run` launches Playwright (`playwrightgo.Install` may download browsers on first run), opens a page, optionally navigates to `e.URL`, then `performActions` dispatches each action sequentially, emitting `core.ProgressEvent`s.
4. `--repeat N` re-runs the whole executor N times; `--output json|html|text` wraps the emitter in a `CollectingEmitter` and builds a report (`playwright/report.go`).

### Parser (lib.go) — non-obvious details

- The grammar is defined by participle struct tags on `PlaywrightAction`, `Action`, `MetaField`, etc. Adding an action means adding its name to the `actions` slice in `lib.go` (which builds the lexer's `Action` regex) **and** to `actionMap` in `playwright/actions.go`, or parsing/runtime will disagree.
- Action names are sorted by descending length before building the lexer regex: participle's simple lexer is first-match-wins and Go regex alternation is leftmost-first, so shorter prefixes would otherwise shadow longer names (`As` vs `Always`). Keep the sort if you touch `lexerActionsFromMap`.
- `Action` and `MetaField` carry `Pos lexer.Position` (auto-filled by participle) — use it for line numbers in validation and failure reporting.
- Actions accept up to four optional operands (Selector, Arguments, Variable, Number). Post-parse validation requires at least one operand except for the `operandlessActions` map (`GoBack`, `GoForward`, `Refresh`) and any `Expect*` action (assertions target the previous locator). Add new no-arg actions to `operandlessActions`.
- `Use "path"` is handled inside `Parse`: the imported file's actions are spliced in, with relative paths resolved against the importing file's directory.
- `Selector` also accepts the `GetByRole("...")` form.
- Frontmatter fields (before a `---` separator): `ID|Title|URL|Description|Headless|Browsers|Browser|CDPEndpoint|Extends|FakerSeed|Actors|Mode|Timeout`. `Headless` value is the literal string `yes`. Comments are `#` or `;`; strings must be double-quoted (single quotes fail to parse).
- Pre-existing quirk: single-operand text assertions (`ExpectText "..."`) put the string in the Selector slot while the assertion implementations read the Content slot; two-operand forms (`ExpectAttr "name" "value"`, where the first operand is an assertion parameter, not a CSS selector) are the reliable form. `ExpectToContainText`/`ExpectToContainClass` never match a `performAssertion` case (name-minus-Expect is `ToContainText`, cases expect `containtext`) and error as unsupported.
- `Extends` inheritance (`ResolveExtends`): value grammar is `"<path>"` or `"<path>;Field1,Field2"` (split on first `;`); merge is **local-wins** (never overwrite a field the child declares); parent files are resolved recursively with cycle detection; `Extends` itself is never inherited.
- `FakerSeed` frontmatter seeds gofakeit for deterministic `{{faker.*}}` output.

### Multi-actor scenarios (actors.go, playwright/actors.go, playwright/bus.go)

- A file is multi-actor if frontmatter declares `Actors : "alice,bob"` or any `As "name"` action appears. `basi.CompileScenario` (root package) validates (duplicate actors, undeclared `As` targets, actions before first `As`, unknown signals/barriers, unknown `Mode`) and produces a `Scenario` with an actor-tagged `Timeline`; `As` actions are consumed at compile time.
- Only `Mode : "sequential"` is implemented (the default). `concurrent` compiles but `basi run` rejects it with a clear error; concurrent groundwork exists (per-actor contexts, `SignalBus` interface, mutex-guarded `CollectingEmitter`, ctx cancellation) but playwright-go multi-goroutine safety is unverified.
- Runtime actions: `Signal "<name>" [$var]`, `Await "<name>" [seconds]` (binds `$<name>`; in sequential mode fails immediately if unsent), `Capture "<sel>" ["<attr>"] $var`, `Barrier "<name>"` (no-op at runtime in sequential mode; static validation is the enforcement). All are dispatched as early returns in `dispatchSingleAction` **before** selector interpolation, like `Extract`/`Fuzz`.
- Multi-actor runs get `ExecutionContext.StrictVars = true`: referencing an unset `$var` fails the action instead of passing the token through (single-actor runs stay lenient).
- `cmd/run.go` splits the timeline into contiguous same-actor `ActorSegment`s; `Executor.runMultiActor` creates one browser context per actor and walks segments. Failures screenshot the actor's page into `--output-dir` (`-o`), mark later actors `cancelled`, and the per-actor `MultiActorResult` is returned even on failure for the report (`--output json|html` includes an `actors` section).
- Failure-status rule: an actor is `passed` only if it completed all its steps; actors after the failure point are `cancelled`.

### Executor (playwright/) — non-obvious details

- **Special actions short-circuit before interpolation.** `Always`, `Extract`, `Fuzz`, `Eventually`, `Next`, and the multi-actor actions (`Signal`, `Await`, `Capture`, `Barrier`) are handled by early returns in `dispatchSingleAction` (playwright.go), *before* `$var` / `{{faker.*}}` interpolation runs — these actions intentionally overload `Selector` as a variable name or config expression, so don't "fix" that by interpolating earlier.
  - `Extract` stores text content under `action.Selector` (the variable name is in Selector, the CSS selector in Content).
  - `Fuzz`'s `Selector` field carries `"stepCount [scopeSelector] [ignoreSelector]"` (space-separated), not a CSS selector.
- Normal actions get `Selector` and `Content` interpolated on a loop-local copy each iteration, so repeated runs regenerate fresh faker values and re-read variables.
- **Assertions target the previous locator.** `Expect*` actions resolve against the last `Find*`/`Expect*` locator (`lastLocator`), or fall back to the previous action's (interpolated) selector; an `Expect*` at step 0 is an error. `StubExpectAction` in `actionMap` is a deliberate no-op — real assertion logic is in `expect.go` (`performAssertion` dispatches on the lowercased action name minus the `Expect` prefix).
- Invariants (registered via `Always`) are re-checked after every action listed in `IsMutatingAction` (property_testing.go).
- Interpolation syntaxes: `$var` (variables set by `Extract`) and `{{faker.type}}` (playwright/faker.go; unknown types are left unchanged with a logged warning).
- Browser selection: anything other than `firefox` silently becomes `chromium`. CDP endpoints must start with `wss://`; extra CDP headers come from the `CDP_HEADERS` env var (JSON object) to support platforms like Cloudflare.
- YAML files are also accepted by `basi run` (unmarshalled directly into the `Executor`), bypassing the DSL parser.

## Testing approach

- Parser tests (`lib_test.go`, `extends_test.go`) use inline content strings and `t.TempDir()`-style file fixtures; failure cases are table-driven strings that must NOT parse.
- Playwright tests (`playwright/playwright_test.go`) drive a local in-test HTML fixture (`testPage` const) through `performActions` with `core.NoopEmitter{}`; they need Playwright browsers installed but hit no external sites.
- When adding a DSL action, cover it in `lib_test.go` (parse ok / parse fail) and `actionMap`/executor tests.

## Gotchas

- `ExecutorAction.Selector` is dereferenced unconditionally in `NewExecutorAction` (`act.Selector.Selector`) — parser validation guarantees a non-nil Selector for most actions, but keep this in mind when constructing actions programmatically.
- `playwrightgo.Install` runs on every `Executor.Run` and can download browsers on first use (slow, network-dependent); this is why browser tests are non-blocking in CI.
- `internal/experimental` (docgen, playwrightgen) is explicitly unstable.
- `core/` is adapted from OVH venom (Apache 2.0); upstream naming quirks (e.g. `H` map type, `yml:` vs `yaml:` tags in `core/types.go`) are inherited.
- Website docs live in `website/docs/` and build with uv: `cd website && uv sync` then standard mkdocs commands.
- Releases go through `.goreleaser.yaml` (CGO_ENABLED=0, linux/windows/darwin) triggered by `v*` tags.