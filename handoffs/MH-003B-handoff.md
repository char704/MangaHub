# MH-003B handoff — Manga Browser and Details

**CP3 status** PASS. Verified on Windows 10 x64 with Go 1.27.3 on 10 December 2026, Bangkok time.

## Objective and commits

Add REST-backed manga browsing and details to the TUI while keeping the existing authentication and backend contracts.

| Item | Reference |
| --- | --- |
| Target | `main` |
| Branch | `codex/phase-3b-manga-browser` |
| Accepted Phase 3A PR head | `eb321937bf1eaea455f8ccea41c719161d252c94` |
| Phase 3A merge and MH-003B base | `d245ac0f0efb98a9e2310b741b7aecaf427ec232` |
| MH-003B implementation | `c6db0d23bb3c0c84efd313bd0687e4101bf6b827` |

GitHub reported [PR #1](https://github.com/char704/MangaHub/pull/1) mergeable and clean at the accepted head. Its three commits and four changed paths matched the accepted Phase 3A work. Local `main` was updated with `git pull --ff-only origin main` and the working tree was clean before the Phase 3B baseline checks.

## Design and contracts

- The TUI uses `APIClient` for `GET /api/manga`, `GET /api/manga/:id`, and `GET /api/genres`. It reuses the Bearer header, per-request contexts, five-second HTTP timeout, bounded JSON decoding, and structured API errors.
- Browser searches on Enter. The API returned HTTP 400 with `invalid_request` for an empty query, so the Browser prompts for a title before sending a request. Selecting a genre reruns a submitted query at offset zero. Changing the search input cancels pending work and resets the page. Pages use 20 results and stop at the reported total.
- Details fetches the selected ID and renders title, author, genres, status, chapter count, and description in a scrollable view. Esc restores the existing Browser widgets and selection. Add to Library is disabled and reserved for Phase 4.
- Requests run outside the UI event loop. Completion handlers are posted back through the terminal event queue. A canceled request cannot apply a queued result. Navigation and logout cancel the relevant requests, and a 401 clears the session and returns to Login. Search, Details, and genre loading can retry through `r`.

## Changed files

- `README.md`
- `HANDOFF.md`
- `handoffs/MH-003B-handoff.md`
- `internal/client/manga.go`
- `internal/client/manga_test.go`
- `internal/tui/app.go`
- `internal/tui/manga.go`
- `internal/tui/manga_test.go`
- `internal/tui/screens/main.go`
- `internal/tui/screens/manga.go`

## Build and test evidence

| Check | Observed |
| --- | --- |
| Baseline `go build ./...` on updated main | Exit 0 |
| Baseline `go test -count=1 ./...` on updated main | Exit 0 |
| `gofmt -l .` | Empty output |
| `go mod verify` | Exit 0, `all modules verified` |
| `go build ./...` | Exit 0 |
| `go test -count=1 ./...` | Exit 0 |
| `go vet ./...` | Exit 0 |
| `CGO_ENABLED=1` and `go test -race -count=1 ./...` | Exit 0 with WinLibs GCC 16.2.0 and MinGW-w64 14.0.0 |
| Temporary live-backend `TestCP3Live` probe | PASS in 57.87 seconds, including the Catalog stop/restart coordination |

The committed tests cover URL query and path encoding, the Bearer header, decoding, API errors and request cancellation, TUI query submission, filter changes, pagination boundaries, selection preservation, timeout messaging, superseded searches, retry, and invalid-session cleanup.

## CP3 expected and observed

Catalog, API, and TUI ran independently through `go run ./cmd/catalog`, `go run ./cmd/api`, and `go run ./cmd/tui`. In the native Windows terminal the TUI logged in, opened Browser, found four live matches for `oo`, and opened details for *Bento for the Moon*. The table below records the separate scripted run of the same TUI event loop with a tcell simulation screen and the real HTTP API and Catalog. Scripted input was used for exact keystrokes because the automated Windows terminal duplicated some input. The unknown-ID case entered Details directly since the Browser lists valid IDs from the backend.

| Scenario | Expected | Observed |
| --- | --- | --- |
| Login → Browser → search `Lanterns` | Authenticated search shows `manga-001` | One row, `manga-001`, *Lanterns Beyond the Vale* |
| All genre filters | Each filter returns only matching real data and starts at offset zero | With query `a`, Action returned 8 rows, Fantasy 17, Romance 9, and Slice of Life 12. Every item matched its selected genre. |
| Pagination | No duplicate or missing records, and Previous returns to the first page | Query `a` gave 20 + 4 rows. All 24 IDs were distinct and matched the ordered results of one live 50-result request. Previous returned to offset 0. |
| Details metadata | All six fields display for the selected manga | *Lanterns Beyond the Vale*, Minh An, Action and Fantasy, ongoing, 42 chapters, and the backend description were displayed. |
| Return from Details | Browser keeps the prior query, filter, page, and selected row | The live probe returned to the `Lanterns` result and its selected row. The committed event-loop test also verified preservation on page two with Fantasy selected. |
| No results | A valid unmatched query displays an empty state | Browser showed `No manga matched this search.` |
| Unknown manga ID | Details handles a 404 with a readable error | The live API returned 404 and Details showed `Manga not found.` |
| Unauthenticated requests | Search, Details, and Genres reject anonymous requests | All three returned HTTP 401. |
| Stop Catalog while API stays up | API remains healthy | Catalog stopped and port 9092 closed. The same API process, PID 16212, returned HTTP 200 on health. |
| Search and Details during outage | Both show retryable unavailability and stay responsive | Both displayed `Catalog temporarily unavailable.` and handled further UI events. |
| Restart Catalog and retry | Pressing `r` restores Search and Details with original parameters | Catalog restarted under PID 17972, API retained PID 16212, and both retries returned the original `manga-001` result. |
| Logout | Login reappears and prior session and browse data are cleared | Login reappeared, the user and token were cleared, Browser and Details state was released, and a subsequent request returned HTTP 401. |

## Hygiene, limits, and next action

- The branch diff is limited to the ten listed paths. The Go module files, backend implementation, database schema, and Protobuf contracts are unchanged. The diff includes no real secrets, local database files, binaries, or temporary smoke probe. The smoke services used temporary SQLite paths outside the checkout.
- The runtime check used the local seeded Catalog on Windows 10 x64. The detailed keyboard and outage scenarios used the scripted terminal described above. The REST contract requires a nonblank title query, so the Browser does not offer a genre-only listing.
- Request Project Manager review of MH-003B and Developer A review of the REST integration. Leave the Phase 3B PR open and wait for acceptance before merging or beginning Phase 4.
