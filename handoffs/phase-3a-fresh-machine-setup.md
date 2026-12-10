# MangaHub Phase 3A Windows setup handoff

Verification ran on 10 December 2026 in Bangkok time. The Windows development environment is ready, and Phase 3A is awaiting review.

## Repository

| Item | Value |
| --- | --- |
| Repository | [char704/MangaHub](https://github.com/char704/MangaHub) |
| Windows checkout | `E:\MangaHUb` |
| Target branch | `main` |
| PR branch | `codex/fresh-machine-setup` |
| Pull request | [PR #1](https://github.com/char704/MangaHub/pull/1) |

## Commit references

| Reference | SHA |
| --- | --- |
| Base commit | `349dc4d03894341a9ba246691559d2c40d70e2a1` |
| Phase 3A implementation commit | `46871c677ddf7fa9ecc3cf69147d65b4a9c4ca6f` |
| Initial handoff delivery commit | `f4869954ddf274425397d61e19c92913750e57df` |

The verified commit updates the English README, corrects the Catalog outage test in `internal/httpapi/manga_test.go`, and removes the repeated Fantasy genre from `manga-006` in `seed/manga.json`. This handoff is a follow-up documentation commit on the same branch.

## Files changed in PR #1

- `README.md`
- `internal/httpapi/manga_test.go`
- `seed/manga.json`
- `handoffs/phase-3a-fresh-machine-setup.md`

The PR diff review confirmed that the PR changes include no real secrets or local database files. The README uses disposable example credentials. This verification covered only the four files in the PR diff.

## Windows environment and setup

| Item | Verified value |
| --- | --- |
| OS and shell | Windows 10 build 19045, x64, PowerShell |
| WinGet | `v1.30.320` |
| Git for Windows | `2.51.0.windows.1` from `D:\git\Git\cmd\git.exe` |
| Go | `go1.27.3 windows/amd64` from `C:\Program Files\Go\bin\go.exe` |
| Race-test compiler | WinLibs GCC 16.2.0, MinGW-w64 14.0.0, UCRT POSIX release 3 |

The machine was inspected before installation. The standalone Git installation attempt through WinGet reported success before the existing Git location on `D:` was identified. The final PATH check resolved Git to `D:\git\Git\cmd`. Go 1.27.3 and WinLibs were installed through WinGet, and a refreshed PATH resolved Git, Go, and GCC.

On a clean Windows x64 machine, check which tools are already available before running the relevant install command.

```powershell
Get-Command git, go, winget -ErrorAction SilentlyContinue
winget --version
winget install --id Git.Git --exact --scope user --source winget
winget install --id GoLang.Go --exact --version 1.27.3 --source winget
winget install --id BrechtSanders.WinLibs.POSIX.UCRT --exact --version 16.2.0-14.0.0-r3 --scope user --source winget
```

Open a fresh PowerShell after installing. If needed, add the installed Git `cmd` directory, Go `bin` directory, and WinLibs `mingw64\bin` directory to PATH. The verification ran `git --version`, `go version`, and `go env`. Go reported `GOOS=windows`, `GOARCH=amd64`, and the repository's `go.mod`.

```powershell
git -c core.autocrlf=false clone --branch codex/fresh-machine-setup https://github.com/char704/MangaHub.git
Set-Location MangaHub
git config --local core.autocrlf false
go mod download
go mod verify
```

The initial checkout used the requested `main` base and then created the PR branch. A second clone of the pushed branch verified LF formatting and module checksums. The local Git setting preserves LF line endings for Go formatting checks. Dependency versions and module manifests were preserved.

## Build and test evidence

| Command | Observed result |
| --- | --- |
| `go mod download` | Exit 0 |
| `go mod verify` | Exit 0, `all modules verified` |
| `gofmt -l .` | The initial CRLF checkout listed Go files. After restoring LF endings, output was empty, including in a fresh clone of the pushed branch. |
| `go build ./...` | Exit 0 |
| `go test ./...` | Exit 0. A second run using `-count=1` also passed. |
| `go vet ./...` | Exit 0 |
| `go test ./internal/httpapi -run '^TestMangaEndpointsAndCatalogUnavailable$' -count=10 -timeout=30s` | All 10 runs passed. |
| `go test -race ./...` | Initial exit 2 because cgo was disabled. After installing WinLibs and enabling cgo for the test process, the rerun exited 0. |

For the race rerun, `go env CGO_ENABLED CC` reported `1` and `gcc`. GCC resolved `libsynchronization.a` to an existing absolute path.

```powershell
gcc --version
gcc --print-file-name libsynchronization.a
$env:CGO_ENABLED = "1"
go test -race ./...
Remove-Item Env:CGO_ENABLED
```

The corrected outage test stops the in-process Catalog gRPC server, checks HTTP 200 on health, and checks HTTP 503 with `service_unavailable` on authenticated search. The gRPC test dialer honors context cancellation. The test uses no sleeps.

## Runtime and recovery evidence

Run these programs from the repository root in three separate PowerShell terminals. Use the [README environment block](../README.md#run-locally) in each terminal. The smoke test used process-scoped settings, disposable credentials, and local SQLite databases.

| Terminal | Command | Observed connection |
| --- | --- | --- |
| Catalog | `go run ./cmd/catalog` | gRPC on TCP 9092 |
| API | `go run ./cmd/api` | HTTP on TCP 8080 |
| TUI | `go run ./cmd/tui` | Connected to `http://127.0.0.1:8080` |

- Direct Catalog `GetManga` for `manga-001` returned *Lanterns Beyond the Vale*.
- API health returned HTTP 200. Registration returned HTTP 201, login returned HTTP 200 with a token, and authenticated `/api/me` returned HTTP 200.
- Search without a token returned HTTP 401. Authenticated `GET /api/manga?q=Lanterns` returned HTTP 200 with one result, `manga-001`. Authenticated details returned HTTP 200, and the details for `manga-006` returned a single Fantasy genre.
- Stopping Catalog with Ctrl+C removed its listener while API stayed on the same process. API health remained HTTP 200, and authenticated manga search returned HTTP 503 with `service_unavailable` in 2 ms on the local smoke run.
- Restarting Catalog restored its direct gRPC call, authenticated search, and details while API continued running. Search returned HTTP 200 in 8 ms on the recovery run.
- The TUI displayed `API: OK`. A disposable user registered and signed in through the TUI. **Check session** displayed `Session is valid.`, and **Logout** returned to Login. The TUI exited with Ctrl+C.

## Known limitations and next step

- The TUI session lives in memory. Manga Browser and Details screens remain Phase 3B work. Phase 3A exposes manga search and details over HTTP.
- TCP 9000 and UDP 9001 are configuration placeholders. Phase 3A listens on HTTP 8080 and gRPC 9092.
- The programs read process environment variables. `.env.example` is a reference file and `.env` requires explicit loading. Protobuf stubs are committed, so `protoc` is optional for build and test. Stub regeneration was outside this verification.
- Verification covered Windows 10 x64 with the listed toolchain and local smoke traffic. The measured outage and recovery latencies reflect those individual local requests.

Recommended next step is Project Manager review and acceptance of [PR #1](https://github.com/char704/MangaHub/pull/1). Phase 3B remains paused pending that decision.

Phase 3B has not started.
