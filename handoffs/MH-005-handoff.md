# MH-005 — F04 UDP Chapter Notifications

## CP4 baseline and implementation

- Repository `char704/MangaHub`, branch `codex/MH-005-udp-notifications`, target `main`.
- GitHub PR #4 had merged at `0e48391c3dd73737c6beb445da2f4ee2ffd601c7`. Local main was synchronized with `git pull --ff-only origin main` and the working tree was clean at the same SHA before implementation.
- The preflight ran `go build ./...`, `go test -count=1 ./...`, `go vet ./...`, and `go test -race -count=1 ./...`. Each exited 0. Race checks used process-scoped `CGO_ENABLED=1` and `CC=gcc`.
- Windows 10 Pro x64 build 19045, Go 1.27.3 windows/amd64, Git 2.51.0.windows.1, and WinLibs GCC 16.2.0 MinGW-w64 x86_64 UCRT.
- Implementation commit `dc57b3240010eb7d4d3f7b94714c85963e6003d0`. The handoff delivery commit follows it on the same branch.

## Changed files

| Area | Files |
| --- | --- |
| Configuration and entry points | `.env.example`, `cmd/api/main.go`, `cmd/tui/main.go`, `internal/config/config.go` |
| Release route and tests | `internal/httpapi/manga.go`, `internal/httpapi/manga_test.go`, `internal/httpapi/router.go` |
| UDP | `internal/udpnotify/client.go`, `internal/udpnotify/server.go`, `internal/udpnotify/udp_test.go` |
| TUI and tests | `internal/tui/app.go`, `internal/tui/library_test.go`, `internal/tui/manga.go`, `internal/tui/notifications.go`, `internal/tui/notifications_test.go`, `internal/tui/screens/main.go`, `internal/tui/screens/manga.go` |
| Operator docs and demo | `README.md`, `HANDOFF.md`, `handoffs/MH-005-handoff.md`, `tests/udp_live.ps1` |

The change list contains no real credentials, local database files, binaries, Web ZIP changes, or additional standalone handoffs. The independent Web commit `62fc26eb26d4d72e38b992310cf5984d88d43dee` remains an ancestor.

## Release and UDP contracts

`POST /api/admin/manga/:id/release` accepts `{"total_chapters":43}`. A valid Bearer JWT is required first (401 for missing or invalid JWT). The API then compares `X-Admin-Release-Key` against the API process's `ADMIN_RELEASE_KEY` using constant-time SHA-256 digest comparison. A missing, empty, or incorrect key returns 403. There is no default release key.

The request shares one three-second Catalog deadline across `GetManga` and `UpdateChapters`. The first RPC supplies the authoritative title. The second commits a strictly increasing positive total. On success, the route returns `{"manga_id":"manga-001","total_chapters":43}` and enqueues one event with the returned manga ID and chapter and the API's UTC timestamp. Transport failure is independent of the committed release. A gRPC timeout can leave the write outcome unknown. Direct gRPC is a trusted internal interface.

Datagrams carry one JSON object up to 2,048 bytes. The server reads the full UDP datagram into a fixed-size buffer so oversized packets cannot be accepted as shorter valid packets. Example shapes follow.

```json
{"type":"subscribe","token":"<JWT>","seq":1,"all":true}
{"type":"subscribe","token":"<JWT>","seq":2,"manga_ids":["manga-001"]}
{"type":"subscribed","seq":2}
{"type":"unsubscribe","token":"<JWT>","seq":3}
{"type":"unsubscribed","seq":3}
{"type":"new_chapter","manga_id":"manga-001","title":"Lanterns Beyond the Vale","chapter":43,"released_at":"2026-12-11T00:00:00Z"}
```

- The server verifies signature, subject, and expiration on each control request. It derives delivery addresses from the socket and keeps no raw tokens. Subscribe selects all manga or up to 32 distinct exact IDs, each at most 64 bytes. Invalid, stale, or rejected controls receive no ACK.
- The registry caps subscriptions and tombstones at 1,024 addresses. For each retained address, one authenticated subject owns a positive sequence watermark. A higher sequence replaces the intent. A duplicate matching intent renews it. Lower sequences or conflicting duplicates cannot reverse it. An address can be assigned to a different identity after the previous entry's 120-second retention window. JWT expiry stops delivery immediately, even if the retained sequence watermark still exists. The server checks expiry on fan-out and sweeps the registry every 30 seconds.
- A 64-event queue decouples release from UDP writes. A full queue drops announcements. The server snapshots matching destinations before writes, sends once per endpoint, and bounds each write to 100 ms. An isolated send failure allows delivery to continue. API shutdown closes the UDP socket and joins its worker. UDP bind or runtime failure leaves HTTP and TCP running.
- Each TUI login owns a connected UDP socket after the first subscription. Each session starts OFF, can follow all titles or one title, and confirms only a matching ACK. It sends initially, retries after roughly 750 ms and 2.25 seconds, reports unconfirmed after a three-second ACK window, and refreshes enabled subscriptions every 60 seconds. Deliberate disable changes local state immediately and attempts unsubscribe. Logout or quit cancels the session and closes the socket after a best-effort unsubscribe.
- The Notifications panel shows title, chapter, and local timestamp, with newest arrivals first. It caps history and unread count at 100, deduplicates by manga ID and chapter within retained history, and marks alerts read when opened. Old session updates are discarded. Notifications never change Catalog metadata or personal progress.

## Observed CP5 evidence

| Check | Observed result |
| --- | --- |
| Native two recipients and one OFF session | Separate Windows terminal sessions signed in as the same disposable reader twice and as a different guest. Both reader panels showed `SUBSCRIBED` and displayed *Lanterns Beyond the Vale*, chapter 43. The guest showed `OFF` and `No chapter alerts yet.` Catalog GET returned 43, including after a Catalog restart. |
| Native missing receiver | Repeated delivery for chapter 44 after the menu fix. Force-stopped one disposable reader process. Chapter 45 returned HTTP 200 and appeared in the surviving native panel. |
| Native UDP bind failure | A second API process on separate HTTP/TCP ports with a separate disposable user database could not bind the occupied UDP address. It logged degraded notifications, returned HTTP health 200, returned `auth_ok` over TCP, and successfully released chapter 46. Catalog GET returned 46. |
| Native CP4 progress and user isolation | Two other native reader windows opened My Library with TCP connected. After the REST progress update to chapter 14 both displayed `reading 14`, version 4. The guest's library showed chapter 0, and its REST state agreed. |
| Native restart, recovery, and concurrent UDP/TCP | After API shutdown, the surviving Notifications panel changed to `UNCONFIRMED` and My Library showed TCP `RECONNECTING`. After API restart the same notification session returned to `SUBSCRIBED` on heartbeat and TCP returned to `CONNECTED`. Catalog independently restarted with the same database and still returned 46. Ran the chapter 47 release and chapter 15 progress requests concurrently. The notification panel displayed chapter 47. Both same-account library windows displayed progress chapter 15, version 5. The guest remained at chapter 0. |
| HTTP integration | The authenticated HTTP route used real Catalog gRPC over an in-memory transport, separate SQLite stores, and a real loopback UDP socket. A valid release returned 200 and delivered one event with authoritative ID and title. Missing or invalid JWT, missing or wrong key, malformed body including trailing JSON, nonpositive/equal/decreasing totals, nonexistent manga, and Catalog shutdown yielded expected errors and no extra announcement. A separate stub test verified disabled key with zero Catalog calls, an Internal update failure, and a deadline failure with no publication. |
| UDP protocol and lifecycle | Real sockets exercised exact filters, multiple endpoints under the same account, unsubscribe ACKs and retained ordering, wrong identity and invalid/expired JWT rejection, clock-driven renewal and both expiry paths, malformed/truncated/oversized datagrams, invalid filters, registry capacity and reclamation, and injected send failure with another receiver still receiving. The client test observed an ACK timeout, renewal after server restart at the same address, filtered delivery, OFF behavior, and logout unsubscribe. |
| Simulated TUI and simultaneous transports | tcell simulation used real UDP, real TCP, REST, and a Catalog stub. Observed one unread count from duplicate announcements, read-on-open, title filtering and independent sessions, history eviction at 100, obsolete-event rejection while OFF, and empty state after signing in as a different account. TCP progress reached both reader models during the UDP test, and the UI stayed responsive. Existing TUI and TCP lifecycle tests also ran in the full suite. |

The live processes used temporary SQLite files and loopback HTTP 34880, gRPC 34892, TCP 34890, and UDP 34891. The degraded service used HTTP 35880 and TCP 35890. Windows terminal automation duplicated raw character input, so the native smoke's disposable account names used doubled spellings. One active Notifications terminal remained open after the automated Ctrl+C input during final cleanup and was force-stopped. Graceful UDP client cancellation and logout were verified in automated tests. Removed the disposable files and verified that all demo listeners were closed.

### Verification commands

| Command | Result |
| --- | --- |
| `gofmt -l .` | Exit 0, empty output |
| `go mod verify` | Exit 0, all modules verified |
| `go build ./...` | Exit 0 |
| `go test -count=1 ./...` | Exit 0 |
| `go vet ./...` | Exit 0 |
| `go test -race -count=1 ./...` | Exit 0 using `CGO_ENABLED=1` and `CC=gcc`. Settings restored in the test process. |
| `go test -count=3 -run 'TestNotifications\|TestClient\|TestServer' ./internal/udpnotify ./internal/tui` | Exit 0 |
| Same focused command with `-race` | Exit 0 across three repetitions using the configured GCC and CGO environment |
| `./tests/library_live.ps1 -Phase <phase> -Api http://127.0.0.1:34880` | Initial, Outage, Recovery, and Persistence all passed across Catalog and API restarts. |
| `./tests/udp_live.ps1 -Phase <phase> -Api http://127.0.0.1:34880` | Setup, Release, Check, and Progress exited 0. The README gives the sequence and disposable credential setup. |

## Defects found and retested

- The sixth Main menu button was clipped at 80 columns. The form used a single row for buttons in its default layout. Switched the signed-in form with notifications enabled to the wrapping layout. All six labels, including Notifications, were visible in all three fresh native sessions, and live chapter 44 reached both reader panels.
- The initial tcell test toggled twice inside the keyboard debounce window and mixed its synthetic history-fill events with outstanding real UDP messages. The test now waits for the live alerts and the debounce window before checking history and OFF state. The corrected case passed three repetitions.

## Limits and PM review

UDP is best effort. It can lose, reorder, or duplicate announcements, including around API restart or socket changes. It offers no replay, receipt guarantee, strong source authentication, or indefinite replay protection. JWTs travel in plaintext over raw UDP/TCP. Keep these transports and Catalog gRPC on loopback or a trusted demo network. A UDP listener failure requires API restart to recover. Queue overflow and unreachable peers can leave some clients without an announcement even when the Catalog commit succeeds. Notifications are general chapter announcements rather than private reading-progress data.

**CP5 technical verification PASS.** Pending PM acceptance of the exact PR head. Review the release boundary, UDP ordering, and native evidence before authorizing the merge.
