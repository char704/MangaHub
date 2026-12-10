# MH-004B handoff — Personal Library and TCP Synchronization

**CP4 status** PASS. Verified on Windows 10 x64 using Go 1.27.3 and WinLibs GCC 16.2.0.

## Objective and commits

Deliver My Library in the TUI, with persistent progress and authenticated real-time synchronization between sessions. Record the approved [Roadmap V2](../ROADMAP.md).

| Item | Reference |
| --- | --- |
| Base, verified PR #3 merge | `1d07cbaae0c3773c40de1b488e32f213795618bf` |
| Implementation | `0165c51db68e300606ff7b287e1978f8ccd53c55` |
| Branch | `codex/MH-004B-library-tcp` |
| Target | `main` |

The preflight confirmed PR #3 was merged, local `main` matched the approved base after a fast-forward-only pull, the checkout was clean, and the baseline build and uncached tests exited 0.

At PR creation, remote `main` had advanced to `62fc26eb26d4d72e38b992310cf5984d88d43dee` with one Web workstream ZIP upload. The approved commit above remained the merge base and the verification base. The ZIP is outside the MH-004B diff, and GitHub reported PR #4 mergeable.

## Changed files

| Area | Files |
| --- | --- |
| Documentation and environment | `.env.example`, `README.md`, `ROADMAP.md`, `HANDOFF.md`, `handoffs/MH-004B-handoff.md` |
| Entrypoints | `cmd/api/main.go`, `cmd/tui/main.go` |
| Client | `internal/client/http.go`, `internal/client/library.go`, `internal/client/library_test.go`, `internal/client/manga.go` |
| Configuration | `internal/config/config.go`, `internal/config/config_test.go` |
| Database | `migrations/0001_users.go`, `migrations/0003_library_identity.go`, `internal/db/db_test.go`, `internal/db/library.go`, `internal/db/library_test.go` |
| Library HTTP and service | `internal/httpapi/library.go`, `internal/httpapi/library_test.go`, `internal/httpapi/router.go`, `internal/library/service.go`, `internal/library/service_test.go` |
| TCP | `internal/tcpsync/protocol.go`, `internal/tcpsync/hub.go`, `internal/tcpsync/client.go`, `internal/tcpsync/hub_test.go`, `internal/tcpsync/bridge_test.go` |
| TUI | `internal/tui/app.go`, `internal/tui/library.go`, `internal/tui/library_sync.go`, `internal/tui/library_test.go`, `internal/tui/manga.go`, `internal/tui/screens/main.go`, `internal/tui/screens/manga.go` |

## Architecture and REST integration

- My Library is available from Main. Manga Details enables Add to Library. The library table shows title, personal status, chapter, total chapters, and version. Status choice, direct chapter input, increment/decrement, and delete confirmation are keyboard-accessible. Details returns to the selected library row.
- The new migration backfills each existing entry with a distinct immutable `entry_id`, preserves users and progress, and rejects missing IDs for future inserts. New entries use server-generated UUIDs. Delete/re-add always creates a new ID and starts at chapter 0, version 1.
- GET and POST return `entry_id` with the full item. PATCH and PUT include it in their partial responses. The TUI retains title and total chapters when merging partial responses.
- The TUI sends `{"chapter":12,"expected_version":3,"expected_entry_id":"<entry-id>"}` to PUT. SQLite checks identity and version in the same conditional UPDATE. Stale identity or version returns 409 with `current` progress for the current lifetime. The TUI shows the conflict and waits for a deliberate new edit. PATCH and DELETE use the optional `expected_entry_id` query parameter so a stale dialog cannot mutate a replacement entry. Legacy callers can omit the identity and retain the MH-004A API behavior.
- Library requests and synchronization run outside the UI event loop. UI changes are posted through the existing event queue. Login owns the network context, and logout and application shutdown cancel it. Late results from an earlier login are discarded.

## TCP contract and session identity

The listener runs in the API process. `TCP_ADDR` defaults to `:9000`, and `TCP_SERVER_ADDR` defaults to `127.0.0.1:9000` for the TUI. Frames are UTF-8 JSON followed by a newline. Malformed, incomplete, and oversized frames close the connection. The maximum JSON frame is 64 KiB, the authentication deadline is five seconds, the outgoing queue holds 32 messages per connection, the heartbeat interval is 30 seconds, and the idle timeout is 90 seconds.

```json
{"type":"auth","token":"<JWT>"}
{"type":"auth_ok","user_id":"<subject>","session_id":"<session-id>"}
{"type":"auth_error"}
{"type":"ping"}
{"type":"pong"}
{"type":"progress_updated","payload":{"manga_id":"manga-001","entry_id":"<entry-id>","chapter":12,"version":4}}
{"type":"library_changed"}
```

The server validates the JWT signature and expiration and closes active connections when the token expires. Authenticated peers are grouped by JWT subject. Each peer has one writer and bounded delivery. A full queue disconnects the slow peer, and socket I/O occurs outside the registry lock. Shutdown closes the listener and all authenticated and unauthenticated peers.

The server issues a random session ID on each TCP authentication. The TUI includes it as `X-Session-ID` in library HTTP calls. A committed event can exclude a session only if the ID is in the authenticated HTTP user's session group. An absent, unknown, or other-user ID excludes no session. Bearer authentication remains required. Session IDs and tokens are kept out of server logs.

The notifier publishes progress only after SQLite commit. Successful add, status change, and delete publish `library_changed`, an invalidation that prompts a fresh list. Membership or status notifications and progress events are advisory and may arrive out of order. The database remains authoritative.

## Reconnect and reconciliation

After login the TUI displays CONNECTING, CONNECTED, RECONNECTING, or OFFLINE in My Library. Transport failures reconnect with exponential delays from one to 15 seconds. The client answers ping with pong and stops reconnecting when the server rejects authentication.

The client starts collecting events as soon as it authenticates and fetches a REST snapshot. It buffers up to 64 messages during the fetch. On overflow or an event requiring membership reconciliation, it discards the potentially stale snapshot and fetches again. A newer progress version for the same lifetime is applied, and duplicate or older versions are ignored. An unknown or different lifetime triggers a new snapshot. A buffered newer version wins over an older REST response. Notifications never generate progress PUTs. Library reconciliation is event-driven. The existing health indicator still checks `/api/health`.

## Verification

| Command or check | Actual result |
| --- | --- |
| Baseline `go build ./...` and `go test -count=1 ./...` | Exit 0 for both |
| `gofmt -l .` | Empty output |
| `go mod verify` | Exit 0, all modules verified |
| `go build ./...` | Exit 0 |
| `go test -count=1 ./...` | Exit 0 |
| `go vet ./...` | Exit 0 |
| `go test -count=15 -run 'TestTCPFramingAndOriginIsolation\|TestTCPShutdownAndSlowConsumerIsolation\|TestTCPRepeatedSessionsReleaseConnections\|TestHTTPCommitBridgesToTCPWithValidatedOrigin\|TestLibraryConcurrentWrites' ./internal/tcpsync ./internal/httpapi` | 15 runs passed for each selected test. The pipes are regex alternation. |
| `go test -count=12 -run '^TestLibraryTUILogoutCyclesCancelSession$' ./internal/tui` | 12 runs passed, three sign-in/logout cycles per run |
| `go test -race -count=1 ./...` with `CGO_ENABLED=1` and `CC=gcc` | Final run exited 0 |
| Committed `tests/library_live.ps1` | Initial, Outage, Recovery, and Persistence passed against real services |

The initial race run timed out waiting for TUI fixture logins. Those tests were exercising production-cost bcrypt repeatedly under race instrumentation. The TUI integration fixtures now use a minimum-cost test hash. Production authentication and its tests retain their existing cost. The full race rerun passed. The first live recovery probe returned 503 after Catalog began listening. The same API process recovered on retry, so native library refresh and the remaining harness phases then ran successfully.

## CP4 expected versus observed

**Native** means separate Windows PowerShell terminals running `go run ./cmd/catalog`, `go run ./cmd/api`, and actual `go run ./cmd/tui` processes with disposable SQLite files. **Scripted** tview tests drive the actual UI event loop with a tcell simulation screen and real local HTTP/TCP connections. The scripted service fixture supplies deterministic Catalog responses.

| Scenario | Expected | Observed |
| --- | --- | --- |
| Add, list, and open Details | The chosen manga appears in the personal library and Details | Native Add from Details reported `Added to My Library as plan_to_read.` A REST read confirmed the entry. Native My Library and Details displayed *Lanterns Beyond the Vale*. |
| Change status, edit progress, and delete | Status and chapter stay independent, metadata survives partial responses, and delete requires consent | Scripted UI changed the status, incremented/decremented chapter, set chapter 12 directly, opened Details and returned to the same library, canceled deletion, then confirmed deletion. Title and chapter total were preserved, and the second session observed the changes. |
| Duplicate, invalid chapter, and version conflict | 409, 400, and 409 with current progress | Live HTTP harness received the expected statuses. Scripted UI displayed the duplicate and conflict messages. The stale request made no change. |
| Same account progress push | The peer updates without input or library polling | Native TUI A advanced from chapter 0/version 1 to chapter 1/version 2. Native TUI B displayed chapter 1/version 2 without keyboard input. |
| Origin and cross-user isolation | Only the same-user peers receive the committed event | Real-socket bridge test found no progress frame at the HTTP origin or other-account peer. A forged other-account session ID excluded neither same-user connection. Native third TUI showed an empty library throughout the same-account update. |
| Wire framing and authentication | Fragmented and coalesced frames work, invalid frames and JWTs are rejected | Real-socket tests passed split auth with two combined pings, invalid and expired JWT rejection, live-connection expiry, and malformed and oversized frame closure. |
| Slow peer and cleanup | Slow peer disconnects without blocking active clients | Real-socket test closed an overloaded peer and delivered promptly to a separate active peer. Hub shutdown also closed an unauthenticated connection. |
| Duplicate and out-of-order events | Only higher versions of the same lifetime change progress | Deterministic reconciliation test ignored a duplicate and lower version. A previous lifetime at version 99 could not change the replacement. |
| Delete/re-add identity | Replacement starts at version 1 and is protected against stale operations | SQLite migration and REST tests verified backfill, new ID on re-add, stale PUT 409 with replacement snapshot, and stale PATCH/DELETE 409. Scripted TUI kept the replacement's chapter and version after an old event. |
| Update during reconnect snapshot | An event newer than the captured snapshot survives | Scripted test held the reconnect response after capturing its REST state, committed a newer update, observed it buffered, then released the response. UI ended at chapter 7/version 3. |
| API stop/restart and persistence | Both clients reconnect and reconcile automatically | Both native terminals showed RECONNECTING during API shutdown, then CONNECTED at persisted chapter 1/version 2 after restart. The next write advanced A to chapter 2/version 3 and B received it without input. The MH-004A Persistence phase passed on the same disposable database. |
| Catalog outage/recovery | Library remains responsive, Catalog-dependent HTTP calls fail gracefully and recover | Live list/add/progress returned 503 while health remained 200. Native TUI displayed the Catalog error while TCP stayed connected. After the Catalog connection recovered, `r` reloaded both views. Status and delete succeeded during the outage. |
| Logout and shutdown | Session-owned work and connections terminate | Scripted login/logout cycles verified old session contexts canceled and new sessions authenticated. Repeated transport cycles left no registered sockets. Native clients exited, API and Catalog logged shutdown, and all smoke listeners closed. |

## Reproduction and remaining risks

- Run the committed Go tests for real-socket protocol, HTTP-to-TCP, and scripted multi-client scenarios. For live HTTP regression, follow the four runtime phases in the [MH-004A handoff](MH-004A-handoff.md) using disposable databases.
- For the native demonstration, run the commands and loopback settings in the [README](../README.md#run-locally). Sign two TUI terminals into the same account and a third into a different account. Add a title, open My Library, change chapter in one terminal, then stop and restart API while leaving the TUIs open. Preserve the same `DB_PATH` and JWT secret across restart.
- Raw TCP carries the JWT in plaintext. Use loopback, a trusted private network, or an encrypted tunnel. Events are best-effort and live in memory. REST recovery can wait for Catalog connectivity after downtime and may require **r** if the first snapshot fails. Legacy writes without an entry identity retain their prior semantics and cannot detect a replaced lifetime.
- The PR diff includes only the listed paths. No real credentials, session IDs, databases, or binaries are included. Prior handoffs, module dependencies, and the Catalog contract are unchanged. Disposable smoke databases were removed after shutdown.
- Next action is PM technical review. MH-005 requires separate authorization.
