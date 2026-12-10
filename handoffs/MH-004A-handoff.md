# MH-004A handoff — Library and Reading Progress API

**Final status** PASS. Verified on 10 December 2026 in Bangkok time using Windows 10 x64 and Go 1.27.3.

## Objective and commits

Persist a personal manga library and reading progress behind authenticated REST endpoints. Provide a notifier interface for future TCP synchronization. This task includes the API, service, database, and tests.

| Item | Reference |
| --- | --- |
| Repository | MangaHub |
| Task branch | `codex/phase-4a-library-api` |
| Approved base and PR #2 merge | `b7c829bc66ae4e9ce47a6ef407ebc0947347016b` |
| MH-004A implementation | `0fbc428c5f3ba3e066f1fbc86edb7a5607225850` |

PR #2 was confirmed merged, local `main` matched the approved base after a fast-forward-only pull, and the working tree was clean before baseline verification.

## Changed files

- `HANDOFF.md`
- `README.md`
- `handoffs/MH-004A-handoff.md`
- `internal/db/db_test.go`
- `internal/db/library.go`
- `internal/db/library_test.go`
- `internal/httpapi/library.go`
- `internal/httpapi/library_test.go`
- `internal/httpapi/router.go`
- `internal/library/service.go`
- `internal/library/service_test.go`
- `migrations/0001_users.go`
- `migrations/0002_library.go`
- `tests/library_live.ps1`

## Schema and write behavior

- The existing migration runner applies `0002_library` transactionally. The edit in `0001_users.go` registers the new migration and preserves the original users SQL. An upgrade test confirmed that an existing user, email, password hash, and creation time survived.
- `library_entries` stores `user_id`, `manga_id`, `status`, and `added_at`. Its primary key is `(user_id, manga_id)`, it references `users`, and SQLite enforces the four allowed statuses.
- `reading_progress` stores `user_id`, `manga_id`, `chapter`, `version`, and `updated_at`. Its primary key and cascading foreign key use `(user_id, manga_id)`. SQLite enforces integer chapter and version values, a minimum chapter of zero, and a minimum version of one. The existing connection settings enforce foreign keys on every connection.
- Add creates both rows in one transaction. PATCH changes only the personal status and preserves the progress fields. DELETE cascades to progress. Personal timestamps are UTC RFC 3339 strings.
- Progress writes use one conditional SQL UPDATE and increment version in the same statement. A mismatch returns a snapshot read in that transaction. Omit `expected_version` for last-write-wins, where the last committed write wins. Successful same-chapter writes still increment the version. Rejected writes leave state and version untouched.
- Version ordering applies to one entry lifetime. DELETE followed by POST starts a new lifetime at chapter 0 and version 1. A version from an earlier lifetime is not a safe precondition for a re-added entry. A client should invalidate cached versions on deletion and use the response from the new add.

## REST contract for Developer B

Use the existing login and Bearer token handling. Each endpoint uses the authenticated JWT subject. A client-supplied `user_id` has no effect on ownership. Use the Catalog manga ID as the path segment for PATCH, DELETE, and PUT.

| Request | JSON body | Response |
| --- | --- | --- |
| `GET /api/library` | None | 200 with `{"items":[...]}`. Empty libraries return `{"items":[]}`. Results sort by `added_at` descending and `manga_id` ascending. |
| `POST /api/library` | `{"manga_id":"manga-001","status":"reading"}` | 201 with one full item. An existing entry for the same user returns 409. |
| `PATCH /api/library/manga-001` | `{"status":"completed"}` | 200 with personal fields only. It omits `title` and `total_chapters`. |
| `DELETE /api/library/manga-001` | None | 204 with an empty body. |
| `PUT /api/library/manga-001/progress` | `{"chapter":12,"expected_version":1}` | 200 with the committed progress. A version mismatch returns 409 and `current`. |

Allowed statuses are `plan_to_read`, `reading`, `completed`, and `dropped`. Chapter must be explicitly supplied as an integer from 0 through the Catalog chapter count. `expected_version` is optional and must be a positive integer when supplied. JSON `null` is invalid for either field.

Example full item from POST, also returned inside `items` on GET.

```json
{"manga_id":"manga-001","title":"Lanterns Beyond the Vale","status":"reading","chapter":0,"total_chapters":42,"version":1,"added_at":"2026-12-10T13:34:00.000Z","updated_at":"2026-12-10T13:34:00.000Z"}
```

Example PUT response and subsequent version conflict.

```json
{"manga_id":"manga-001","chapter":12,"version":2,"updated_at":"2026-12-10T13:34:00.100Z"}
```

```json
{"error":{"code":"conflict","message":"reading progress version does not match"},"current":{"manga_id":"manga-001","chapter":12,"version":2,"updated_at":"2026-12-10T13:34:00.100Z"}}
```

On a version conflict, refresh from `current` before deciding whether to resend. Other failures use the same `error.code` and `error.message` fields. Statuses are 400 `invalid_request`, 401 `unauthorized`, 404 `not_found`, 409 `conflict`, 503 `service_unavailable`, and 500 `internal` for unexpected failures. A missing personal entry returns the same 404 whether or not another user owns that manga.

The service uses the existing Catalog `GetManga` RPC for title, chapter count, and existence. List closes its SQL rows before metadata fan-out and uses a three-second overall deadline with up to four concurrent Catalog lookups per service instance. A metadata error fails the whole list. Empty lists, status changes, and deletion work during an outage. Add and progress validate against Catalog before opening a write transaction.

## Notifier boundary

`ProgressUpdated(ctx, userID, event)` receives the authenticated user ID and committed `manga_id`, `chapter`, and `version`. The service calls it once after a successful progress commit and uses a no-op adapter in Phase 4A. Validation failures, conflicts, and database rollbacks do not emit events. The live service contains no TCP listener or broadcaster.

For TCP integration, carry the authenticated origin session in the request context and inject a notifier adapter. Deliver only to sessions of that authenticated user, excluding the originating session. Concurrent callbacks can arrive out of commit order. Use versions to reconcile updates within the same entry lifetime and account for deletion and re-addition. Delivery guarantees are outside Phase 4A.

## Automated verification

| Command or check | Observed |
| --- | --- |
| Baseline build, uncached tests, and vet on approved `main` | All exited 0 |
| `gofmt -l .` | Empty output |
| `go mod verify` | Exit 0, all modules verified |
| `go build ./...` | Exit 0 |
| `go test -count=1 ./...` | Exit 0 |
| `go vet ./...` | Exit 0 |
| `go test -count=30 -run '^TestLibraryConcurrentWrites$' ./internal/httpapi` | All 30 runs passed. Each verified one winner for concurrent adds and conditional updates, plus distinct versions for concurrent unconditional writes. |
| `go test -race -count=1 ./...` | Exit 0 with `CGO_ENABLED=1`, `CC=gcc`, and WinLibs GCC 16.2.0 |

The first focused suite exposed a test assertion that compared the raw SQLite timestamp input to the driver's RFC 3339 result. The upgrade test now compares user fields read through the driver before and after migration. The corrected focused suite and the full uncached and race suites passed.

## Live acceptance

Real Catalog and API processes ran over local gRPC and HTTP using disposable databases. [The PowerShell harness](../tests/library_live.ps1) retains the HTTP checks.

| Scenario | Expected | Observed |
| --- | --- | --- |
| Alice and Bob authenticate | Both can register and log in | Both registrations returned 201 and both logins returned 200 with valid tokens. |
| Alice adds `manga-001` | 201 with Catalog metadata and initial progress | The title resolved to *Lanterns Beyond the Vale*, 42 total chapters, chapter 0, version 1. A body `user_id` for Bob had no effect. |
| Bob accesses Alice's entry | Bob lists no entries and gets 404 on mutations | Bob's list was empty. PATCH, PUT, and DELETE each returned 404. |
| Bob adds the same manga | 201 in Bob's own library | Returned 201. |
| Alice updates progress | Chapter 12 at version 2 | Returned 200 with chapter 12 and version 2. |
| Alice submits a stale version | 409 with current progress | Returned 409 with chapter 12 and version 2 in `current`. |
| Alice submits chapter 43 | 400 for exceeding 42 chapters | Returned 400 with `invalid_request`. |
| Alice adds a duplicate | 409 conflict | Returned 409. |
| Stop Catalog | List, add, and progress yield controlled 503s | With port 9092 closed, the three responses returned 503 in 8, 3, and 5 ms respectively. |
| API stays up during outage | Health 200, status 200, delete 204 | API PID 14708 remained active. Alice changed status without changing progress. Bob deleted his entry. |
| Restart Catalog | List, add, and progress resume | Catalog restarted under PID 19852. API stayed on PID 14708. List returned 200, add 201, and progress 200 with chapter 13 at version 3. |
| Restart API | Login and saved library state survive | API restarted under PID 7288 with the same database. Alice's completed status, chapter 13, and version 3 were preserved. |
| Delete removes progress | Missing progress returns 404, re-add starts fresh | Delete returned 204, subsequent PUT returned 404, and re-add returned chapter 0 and version 1. The committed SQLite test also checked that the progress row was removed. |
| Phase 3B TUI regression | Login, Browser search, Details, return, and logout work | Native `go run ./cmd/tui` displayed `API: OK`. A tcell simulation of the existing TUI event loop against the restarted real services used Alice's login, found `manga-001` for `Lanterns`, showed Details, preserved the Browser query on return, and logged out. |

To reproduce, use a new test database in each service terminal. Set `DB_PATH` for API and `CATALOG_DB_PATH` for Catalog to disposable paths outside the repository. Keep the same paths and API `JWT_SECRET` across restarts. Start the two services with `go run ./cmd/catalog` and `go run ./cmd/api`. In a third PowerShell 7 terminal run the harness in this order:

1. `./tests/library_live.ps1 -Phase Initial` with both services running.
2. Stop Catalog with Ctrl+C and run `./tests/library_live.ps1 -Phase Outage`.
3. Restart Catalog and run `./tests/library_live.ps1 -Phase Recovery`.
4. Restart API against the same test database and run `./tests/library_live.ps1 -Phase Persistence`.

For the TUI regression check, run `go run ./cmd/tui` and use Alice's disposable harness login. Browse `Lanterns`, open the result, return with Esc, and log out.

## Hygiene, limitations, and next action

- The branch diff is limited to the fourteen listed paths. It includes no real secrets, generated databases, binaries, or temporary TUI probe. The live processes were stopped and their disposable SQLite files removed. Module versions, Catalog contracts, TUI source, and networking code are unchanged.
- Listing returns the whole personal library. A slow or unavailable metadata lookup can fail the whole request. There is no persistent Catalog metadata cache. The isolated regression test used simulated input for exact TUI actions against live services.
- Developer B can use the contracts above after PM review. MH-004B requires separate authorization. Leave this PR open for PM technical acceptance.
