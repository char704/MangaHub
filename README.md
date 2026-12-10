# MangaHub

MangaHub runs as three Go programs on Windows. API serves HTTP, TCP progress synchronization, and UDP chapter notifications. It stores users and libraries in SQLite. Catalog serves gRPC and seeds a separate SQLite database. The terminal UI (TUI) supports manga browsing, a synchronized personal library, and chapter alerts.

## Install on Windows

Use Windows 10 or 11 (x64), PowerShell, Git for Windows, and Go **1.27.3** as specified in `go.mod`. Git for Windows `2.51.0.windows.1` was used for verification.

Check the machine first. Install only the tools you need.

```powershell
Get-Command git, go, winget -ErrorAction SilentlyContinue
winget --version
winget install --id Git.Git --exact --source winget
winget install --id GoLang.Go --exact --version 1.27.3 --source winget
```

If WinGet is unavailable, use the official installers from [Git for Windows](https://gitforwindows.org/) and [Go downloads](https://go.dev/dl/#go1.27.3). Open a new PowerShell after installing. If either command is missing, add the installed Git `cmd` directory or Go `bin` directory to PATH. In an existing shell, for the standard install locations, use:

```powershell
$env:Path = "$env:ProgramFiles\Git\cmd;$env:ProgramFiles\Go\bin;$env:Path"
git --version
go version
go env
```

## Clone and verify

```powershell
git -c core.autocrlf=false clone https://github.com/char704/MangaHub.git
Set-Location MangaHub
git config --local core.autocrlf false
go mod download
go mod verify

gofmt -l .
go build ./...
go test ./...
go vet ./...
```

An empty `gofmt -l .` result means the files are formatted. The clone command preserves LF endings so Windows checkout settings do not cause formatting reports.

On Windows x64, the Go race detector requires cgo and a C compiler with MinGW-w64 runtime libraries version 8 or later. WinLibs GCC 16.2.0 with MinGW-w64 14.0.0 provides these libraries. Install it for the race check and add its `mingw64\bin` directory to PATH if WinGet does not expose `gcc`. [Go race detector requirements](https://go.dev/doc/articles/race_detector#Requirements)

```powershell
winget install --id BrechtSanders.WinLibs.POSIX.UCRT --exact --version 16.2.0-14.0.0-r3 --scope user --source winget
# Run the following in a new PowerShell in the repository.
gcc --version
gcc --print-file-name libsynchronization.a
$env:CGO_ENABLED = "1"
go test -race ./...
Remove-Item Env:CGO_ENABLED
```

The GCC library check should print a full path. Ordinary builds and tests use the committed Protobuf stubs. To regenerate them with `make proto`, install `protoc`, `protoc-gen-go`, and `protoc-gen-go-grpc`, and put them on PATH.

## Run locally

Open three PowerShell terminals at the repository root. Set these process-scoped variables in each terminal before starting its program. The application reads the environment directly and does not load `.env.example` or `.env` automatically.

```powershell
$env:HTTP_ADDR = ":8080"
$env:GRPC_ADDR = ":9092"
$env:TCP_ADDR = "127.0.0.1:9000"
$env:TCP_SERVER_ADDR = "127.0.0.1:9000"
$env:UDP_ADDR = "127.0.0.1:9001"
$env:UDP_SERVER_ADDR = "127.0.0.1:9001"
$env:DB_PATH = "mangahub.db"
$env:CATALOG_DB_PATH = "catalog.db"
$env:JWT_SECRET = "local-development-secret"
$env:API_URL = "http://127.0.0.1:8080"
```

Use the example JWT secret for disposable local development only. Keep real secrets and local SQLite files out of Git.

| Terminal | Command | Connection |
| --- | --- | --- |
| 1 | `go run ./cmd/catalog` | Catalog gRPC on TCP 9092 |
| 2 | `go run ./cmd/api` | HTTP on TCP 8080, synchronization on `TCP_ADDR`, and notifications on `UDP_ADDR` |
| 3 | `go run ./cmd/tui` | Connects to `API_URL`, `TCP_SERVER_ADDR`, and `UDP_SERVER_ADDR` |

The API TCP and UDP listeners default to `:9000` and `:9001`. The TUI targets their loopback equivalents by default. Bind HTTP, gRPC, TCP, and UDP to loopback for the local demo.

## Smoke check

In a separate PowerShell, register a disposable local account and use its token to check the catalog-backed routes.

```powershell
$api = "http://127.0.0.1:8080"
Invoke-RestMethod "$api/api/health"
$body = @{
    username = "reader$([guid]::NewGuid().ToString('N').Substring(0, 8))"
    password = "sample-local-password"
} | ConvertTo-Json
Invoke-RestMethod -Method Post "$api/api/auth/register" -ContentType "application/json" -Body $body
$login = Invoke-RestMethod -Method Post "$api/api/auth/login" -ContentType "application/json" -Body $body
$headers = @{ Authorization = "Bearer $($login.token)" }
Invoke-RestMethod "$api/api/me" -Headers $headers
Invoke-RestMethod "$api/api/manga?q=Lanterns" -Headers $headers
Invoke-RestMethod "$api/api/manga/manga-001" -Headers $headers
```

Stop Catalog with Ctrl+C. Health continues to return HTTP 200. Authenticated manga search returns HTTP 503 with error code `service_unavailable`. Start Catalog again and retry search after the API's gRPC connection reconnects.

In the TUI, confirm `API: OK`, use **Register** or sign in with a local account, select **Check session** to confirm `Session is valid.`, then select **Logout** to return to the login screen. The TUI keeps the session in memory.

### Browse manga in the TUI

After signing in, select **Manga Browser**. Enter a title or part of a title, such as `Lanterns`, and press **Enter**. Use **Tab** to move among search, genre, and results. Open the genre dropdown with **Enter** and choose a filter. The browser fetches 20 results per page. Use **Ctrl+N** and **Ctrl+P** to move between pages.

Press **Enter** on a results row to open Manga Details. Use the arrow or page keys to scroll. **Esc** returns to the same browser query, genre, page, and selection. If a catalog request fails, press **r** in Details or with focus outside the Browser search input to retry. From Browser, **Esc** returns to Main, where you can log out.

From Manga Details, press **a** or select **Add to Library**. Open **My Library** from Main or press **Ctrl+L**. Press **s** to change status, **+** or **-** to adjust the chapter, **c** to set it directly, and **d** to review a deletion before confirming. **Enter** opens the selected manga, and **Esc** preserves the library selection on return. **r** retries a recoverable operation or refreshes the library.

My Library shows the TCP connection state. A connected second TUI signed in to the same account automatically receives committed progress changes. After reconnect, the TUI loads a REST snapshot and reconciles events received during that request.

## Personal library API

Send the JWT from `POST /api/auth/login` as an `Authorization: Bearer <token>` header. Library ownership comes from the token subject. Use a manga ID returned by the Catalog-backed search or details endpoint.

| Method and path | JSON request | Success |
| --- | --- | --- |
| `GET /api/library` | None | 200 with `{"items":[...]}`, or `{"items":[]}` when empty |
| `POST /api/library` | `{"manga_id":"manga-001","status":"reading"}` | 201 with the created item, chapter 0 and version 1 |
| `PATCH /api/library/:manga_id` | `{"status":"completed"}` | 200 with the updated personal entry |
| `DELETE /api/library/:manga_id` | None | 204 with an empty body |
| `PUT /api/library/:manga_id/progress` | `{"chapter":12,"expected_version":1,"expected_entry_id":"<entry_id>"}` | 200 with the committed progress |

List items and add responses include `manga_id`, `entry_id`, `title`, `status`, `chapter`, `total_chapters`, `version`, `added_at`, and `updated_at`. The list sorts by `added_at` descending, then `manga_id` ascending. PATCH returns the personal fields, omitting `title` and `total_chapters`. PUT returns `manga_id`, `entry_id`, `chapter`, `version`, and `updated_at`. Timestamps are UTC strings.

Statuses are `plan_to_read`, `reading`, `completed`, and `dropped`. Chapter must be an integer from zero through the current Catalog chapter count. Each successful progress write increments the server-owned version, including writes that repeat a chapter. Omit `expected_version` to use last-write-wins. An explicit version mismatch returns HTTP 409 with the current progress in `current` alongside the standard `error` object.

Changing status leaves progress intact. Deleting an entry removes its progress. A re-added entry has a new `entry_id` and starts at chapter 0 and version 1. Supply the current identity and version on progress writes to guard against updates to an earlier entry lifetime. PATCH and DELETE accept `expected_entry_id` as a query parameter to protect against the same race. Older clients can omit that identity field. A nonempty list, new additions, and progress updates use Catalog. Status updates and deletion remain available during Catalog outages.

See [Roadmap V2](ROADMAP.md) for upcoming tasks and the [MH-004B handoff](handoffs/MH-004B-handoff.md) for the TCP protocol and verification.

## Chapter notifications and protected release

In the TUI, select **Notifications** from Main or press **Ctrl+N**. Each sign-in starts **OFF**. Press **n** on the panel to enable all-manga alerts or turn them off. To follow one title, open its Manga Details and press **f**. A matching server acknowledgement changes the state to **SUBSCRIBED**. An unconfirmed or offline subscription retries in the background. Opening Notifications clears the unread badge. The panel shows the most recent 100 alerts in arrival order, with new arrivals at the top.

`POST /api/admin/manga/:id/release` requires both a valid Bearer JWT and an `X-Admin-Release-Key` matching the API process's `ADMIN_RELEASE_KEY`. An empty or absent server key disables releases. Missing or invalid JWT returns 401. Missing or incorrect key returns 403 after JWT validation. Send `{"total_chapters":43}` for a manga with fewer than 43 chapters. Success returns `{"manga_id":"manga-001","total_chapters":43}`. API queues one announcement after Catalog commits the new total. A Catalog timeout can leave the mutation outcome unknown. Keep direct Catalog gRPC on an internal trusted network.

### Run the CP5 demo

Use PowerShell 7 and fresh local SQLite paths. In the Catalog terminal, set `GRPC_ADDR` to `127.0.0.1:9092` and `CATALOG_DB_PATH` to an unused temporary path, then run `go run ./cmd/catalog`. In the API terminal, set the loopback addresses from **Run locally** (use `127.0.0.1:8080` for HTTP and `127.0.0.1:9092` for gRPC), use an unused temporary `DB_PATH`, and set disposable credentials through masked prompts.

```powershell
$env:JWT_SECRET = Read-Host 'Disposable API JWT secret' -MaskInput
$env:ADMIN_RELEASE_KEY = Read-Host 'Disposable release key' -MaskInput
go run ./cmd/api
```

In the demo terminal, enter the same release key and a disposable reader password. Keep that password for signing in to the three TUIs.

```powershell
$env:ADMIN_RELEASE_KEY = Read-Host 'Same disposable release key' -MaskInput
$env:MH005_DEMO_PASSWORD = Read-Host 'Disposable reader password (8+ characters)' -MaskInput
./tests/udp_live.ps1 -Phase Setup
```

1. Run `go run ./cmd/tui` in three terminals. Sign in as `demo` in two and `guest` in the third. Subscribe from the first two and leave the third OFF.
2. Run `./tests/udp_live.ps1 -Phase Release -Chapter 43`. The harness verifies rejected requests, the release, and the Catalog total. Inspect all three TUI histories.
3. Close one subscriber abruptly. Run the release harness again with chapter 44 and check the remaining subscriber. Restart Catalog with the same database and run `./tests/udp_live.ps1 -Phase Check -Chapter 44`.
4. Open My Library in the remaining TUIs and run `./tests/udp_live.ps1 -Phase Progress -Chapter 12` to check same-account TCP synchronization and guest isolation. A restarted API loses UDP subscriptions. Enabled clients re-register on the next heartbeat, which runs every 60 seconds.
5. Stop the processes and remove the disposable databases and shell variables when finished.

UDP and TCP carry plaintext JWTs. Keep them on loopback or a trusted private network. UDP can lose, reorder, or duplicate packets, and endpoint addresses can be spoofed. Server subscriptions and TUI history are memory-only. A bind or runtime error degrades UDP until API restart. Delivery has no replay or receipt guarantee.
