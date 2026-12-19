# basi Multi-Actor Scenarios: DSL Specification

**Status:** Draft v0.1 (design exploration)
**Target:** extension of [basi](https://github.com/zikani03/basi) (`.basi` files, Go, playwright-go)
**Baseline:** basi v0.6.0 grammar (frontmatter + line-oriented actions)

---

## 1. Purpose

Some web app behaviours need two or more users acting in coordination: invites, approvals, transfers, chat, shared editing, real-time notifications. This spec extends the `.basi` DSL so that a single file can drive several isolated browser sessions ("actors") and coordinate them, so that one actor's successful action can trigger steps in another actor's browser and return results.

### Goals

- Keep the DSL simple enough for non-technical users.
- Require minimal change to the existing parser: new behaviour comes from new action keywords, not new syntax.
- Make failure behaviour predictable: an actor never proceeds on a dependency that failed.
- Support two or more actors.

### Non-goals (v0.1)

- Distributed execution across machines (see §11).
- Conditional logic, loops, or sub-scenarios.
- Per-actor browser engines (Chromium vs Firefox) within one run.

---

## 2. Concepts

| Term | Definition |
|---|---|
| **Actor** | A named simulated user. Each actor has its own Playwright `BrowserContext` (own cookies, storage, session) and `Page`. |
| **Program** | The ordered list of actions belonging to one actor, built by compiling the file. |
| **Signal** | A named message sent from one actor to the others, optionally carrying a string value. |
| **Await** | A blocking wait for a named signal, with a timeout. |
| **Scenario** | The whole `.basi` file: frontmatter plus all actor programs. |

All actors share one Playwright browser instance. Isolation comes from separate browser contexts, not separate processes. Contexts may run headed, giving one window per actor.

---

## 3. File structure

A multi-actor file uses the existing basi structure:

```
<frontmatter fields>
---
<actions>
```

A file is treated as multi-actor if it declares `Actors` in the frontmatter or contains at least one `As` action. Files with neither run exactly as they do today (single implicit actor).

---

## 4. Frontmatter fields

Existing fields (`ID`, `URL`, `Title`, `Description`, `Headless`) are unchanged. New fields:

| Field | Required | Value | Description |
|---|---|---|---|
| `Actors` | yes (multi-actor) | Comma-separated names, e.g. `"alice,bob"` | Declares the actors. Names are case-sensitive and must be unique. |
| `Mode` | no | `"sequential"` or `"concurrent"` | Execution mode (see §6). **Default: see Open Decision D1.** |
| `Timeout` | no | Integer seconds, e.g. `"30"` | Default timeout for `Await` and `Barrier`. Default: `30`. |

All frontmatter values are strings, per the existing grammar.

`URL` acts as the base URL for every actor, so `Goto "/login"` resolves against it for all of them.

---

## 5. Actions

New actions use the existing `Action` grammar (`Action Selector? Arguments? Variable? Number?`). The first string argument parses into the grammar's `Selector` slot and the second into `Arguments`; the executor interprets them per action as defined below.

### 5.1 `As`

```
As "<actor>"
```

Switches the current actor. All following actions, until the next `As`, belong to that actor. `As` may appear any number of times for the same actor; the segments are concatenated in file order.

- The named actor must be declared in `Actors`.
- Actions before the first `As` in a multi-actor file are a parse error.

### 5.2 `Signal`

```
Signal "<name>"
Signal "<name>" $variable
```

Sends signal `<name>` to the other actors, optionally carrying the current value of `$variable`.

- A signal is sent only if every earlier action in the sending actor's program succeeded.
- v0.1 signals are **broadcast** to all other actors.
- A given signal name may be sent once per scenario. Sending the same name twice is a runtime error.
- A signal is retained once sent: an actor that calls `Await` after the signal was sent receives it immediately.

### 5.3 `Await`

```
Await "<name>"
Await "<name>" <seconds>
```

Blocks the current actor until signal `<name>` is received.

- Timeout is the optional number, else the frontmatter `Timeout`, else 30 seconds.
- On receipt, if the signal carried a value, it is bound to the variable `$<name>` in the awaiting actor's scope (see §7.3).
- On timeout, the action fails and the scenario fails (§8).

### 5.4 `Capture`

```
Capture "<selector>" $variable
Capture "<selector>" "<attribute>" $variable
```

Reads a value from the current actor's page into a variable.

- Without an attribute: the element's text content.
- With an attribute: that attribute's value (e.g. `"href"`, `"value"`).
- Fails if the selector matches no element within the action timeout.

### 5.5 `Barrier`

```
Barrier "<name>"
Barrier "<name>" <seconds>
```

Blocks until every declared actor has reached a `Barrier` with the same name. Every actor must reach it, or the scenario times out. Useful as a lightweight rendezvous (for example, all actors logged in before the real test begins).

### 5.6 Existing actions

All existing basi actions (`Goto`, `Click`, `Fill`, `Find`, `Screenshot`, all `Expect*`, and so on) work unchanged and apply to the current actor's page. Existing actions that take string arguments accept variables in their argument position (§7.2).

---

## 6. Execution model

### 6.1 Compilation

Before running, the parser's flat action list is split at each `As` into per-actor programs. Each program holds that actor's actions in file order.

### 6.2 Modes

**`concurrent`**: each actor runs its program in its own goroutine, all at once. The only ordering between actors is what `Signal`/`Await` and `Barrier` enforce. An actor with no `Await` runs immediately and independently.

**`sequential`**: the scenario executes as a single timeline in file order. `As` selects which actor's page receives the next actions. `Signal` and `Await` are still valid: `Signal` records the value, and `Await` checks it is already present, failing immediately if not (it never blocks). This mode reads top-to-bottom as one story.

> **Open Decision D1:** which mode is the default when `Mode` is omitted. Current leaning: `sequential`, for readability and easier debugging, with `concurrent` as opt-in.

### 6.3 Lifecycle

1. Parse the file, validate (§9).
2. Launch one browser (headless per `Headless`).
3. Create one context and page per declared actor.
4. Run programs per the mode.
5. On completion or failure, collect results, close all contexts, close the browser.

---

## 7. Variables

### 7.1 Scope

Variables are scoped **per actor**. A variable captured by alice is not visible to bob unless passed through `Signal`/`Await`.

### 7.2 Use

A variable may be used wherever a string argument is accepted by an action, for example `Fill "#code" $token` or `Goto $link`. Referencing an unset variable fails the action.

### 7.3 Passing between actors

```
As "alice"
Capture "#invite-link" "href" $link
Signal "invited" $link

As "bob"
Await "invited"          # binds $invited in bob's scope
Goto $invited
```

The awaiting actor receives the value in a variable named after the signal. (To keep the first version simple, a signal carries at most one value.)

> **Note:** the variable token syntax (`$name` here) is a placeholder. The final form must match basi's lexer definition of `Variable`.

---

## 8. Failure semantics

- **Action failure.** If any action fails (assertion, missing selector, navigation error), that actor's program stops and the scenario is marked failed.
- **Cancellation.** A failure cancels a shared context. Actors blocked in `Await` or `Barrier` stop immediately rather than waiting out their timeout.
- **No downstream execution.** Because `Signal` only fires after prior actions succeeded, a failed upstream step never triggers a downstream actor's dependent steps.
- **Timeouts.** An `Await` or `Barrier` timeout is a failure, reported with the signal or barrier name.
- **Cleanup.** All contexts are closed on every exit path.

---

## 9. Validation (pre-run)

The parser/compiler must reject:

1. Duplicate actor names in `Actors`.
2. `As` naming an undeclared actor.
3. Actions before the first `As` in a multi-actor file.
4. `Await` for a signal name that no actor ever `Signal`s (static check).
5. `Barrier` names not reached by every actor (static check).
6. An unknown `Mode` value.

Errors should report file, line, and the offending name.

---

## 10. Reporting

Output is a per-actor result list. Each entry contains:

- actor name
- steps executed / total
- status (`passed`, `failed`, `cancelled`)
- on failure: the failing action, its line number, and the error message
- on failure: a screenshot of that actor's page (path in output)

Example:

```
alice  ✓ passed     12/12 steps
bob    ✗ failed      6/9  steps   line 24: ExpectText "Welcome to the workspace"
                                  screenshot: ./out/bob-line24.png
```

An overall exit code is non-zero if any actor failed. A machine-readable format (JSON) is a candidate for a later version.

---

## 11. Examples

### 11.1 Invite flow (two actors)

```
Title   : "Alice invites Bob to a workspace"
URL     : "https://app.example.com"
Actors  : "alice,bob"
Mode    : "concurrent"
Timeout : "30"
Headless: "no"
---
As "alice"
Goto "/login"
Fill "#email" "alice@test.com"
Fill "#password" "secret"
Click "#login"
Click "#invite-member"
Fill "#invite-email" "bob@test.com"
Click "#send-invite"
ExpectVisible
Capture "#invite-link" "href" $link
Signal "invited" $link

As "bob"
Goto "/login"
Fill "#email" "bob@test.com"
Fill "#password" "secret"
Click "#login"
Await "invited" 30
Goto $invited
Click "#accept"
ExpectText "Welcome to the workspace"
Signal "accepted"

As "alice"
Await "accepted" 30
Refresh
Find "bob@test.com"
ExpectVisible
```

### 11.2 Real-time message

```
Title   : "Message appears for the other user"
URL     : "https://chat.example.com"
Actors  : "alice,bob"
Mode    : "concurrent"
---
As "alice"
Goto "/login"
Fill "#user" "alice"
Click "#enter"
Barrier "ready"
Fill "#message" "hello bob"
Click "#send"
Signal "sent"

As "bob"
Goto "/login"
Fill "#user" "bob"
Click "#enter"
Barrier "ready"
Await "sent" 15
Find "hello bob"
ExpectVisible
```

---

## 12. Implementation notes

- **Grammar:** no change to the `Action` struct is required for the new actions. Only the executor's action dispatch table changes.
- **Executor additions:** an `Actor` registry (context, page, variable map, inbox), a signal bus (map of name → value + closed channel, so late awaiters still receive), and a barrier registry.
- **Bus abstraction:** define the signal bus behind a small interface so a networked implementation can replace the in-process one later without changing action code.
- **Tracing:** enable Playwright tracing per context so failures can be inspected per actor.
- **Concurrency:** each actor's page is only touched by that actor's goroutine.

---

## 13. Open decisions

| ID | Decision | Current leaning |
|---|---|---|
| D1 | Default `Mode` | `sequential` |
| D2 | Auth state: preload Playwright `storageState` per actor via a frontmatter field (for example `State : "alice=./auth/alice.json,bob=./auth/bob.json"`) to avoid repeating logins | Add in v0.2 |
| D3 | Signal payload: single string only, or named multi-value | Single string for v0.1 |
| D4 | Per-actor base URL (for example admin portal vs customer app), possibly `As "admin" "https://admin.example.com"` | Deferred |
| D5 | Targeted signals (send to one named actor) for 3+ actors | Broadcast only in v0.1 |
| D6 | Variable token syntax | Must match the existing lexer |
| D7 | Machine-readable (JSON) result output | Later |

---

## 14. Future work

- Networked signal bus (for example NATS or WebSocket) for actors on separate machines.
- Per-actor browser engine selection.
- Retry and `OnFail` handlers.
- Reusable actor snippets (shared login blocks).
