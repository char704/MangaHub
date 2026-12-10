## Handoff Ngày 1 — A→B (Foundation backend)
**Đã xong:**
- Khung dự án Go, module `github.com/ThanhThien334/MangaHub`, ba entry point api/catalog/tui.
- `internal/config`: `Load() (Config, error)` có đủ 8 biến cấu hình; `UsingDefaultSecret()`.
- `internal/logging`: logger `slog` theo từng service.
- API: `GET /api/health`, `gin.New()` + `gin.Recovery()`, graceful shutdown.
- Catalog: TCP listener tạm thời tại `GRPC_ADDR`, chờ SIGINT/SIGTERM.

**Cách chạy/kiểm tra nhanh:**
```powershell
go mod tidy
go test ./...
go build ./...
go vet ./...
```
Mở các terminal riêng từ thư mục gốc repo:
```powershell
go run ./cmd/catalog
go run ./cmd/api
$env:API_URL = "http://127.0.0.1:8080"
go run ./cmd/tui
```
Kiểm tra API trực tiếp:
```powershell
Invoke-RestMethod http://127.0.0.1:8080/api/health
```

**API/contract đã chốt:**
- `GET /api/health` → `200 {"status":"ok","service":"api"}`.
- Cổng giai đoạn Foundation: HTTP `:8080`, catalog listener tạm `:9090`, TCP sync `:9000`, UDP `:9001`.
- TUI nhận URL API từ `API_URL`, mặc định `http://127.0.0.1:8080`.

**Giới hạn hiện tại:**
- Catalog mới mở TCP listener, chưa triển khai gRPC.
- Chưa có database hoặc xác thực.
- `.env.example` là tài liệu tham khảo; ứng dụng đọc biến môi trường trực tiếp, chưa tự nạp file `.env`.

## Handoff Ngày 1 — B→A (Foundation TUI hoàn tất)
**Đã xong:**
- Màn hình Home tview hiển thị MangaHub và trạng thái API.
- `APIClient.Health()` có timeout 5 giây; health polling mỗi 2 giây cập nhật `API: OK/OFFLINE`.
- Có `Register`/`Navigate` cho cấu trúc nhiều màn hình; `q` thoát ở Home, Ctrl+C giữ hành vi mặc định của tview.
- Có unit tests cho API client và `/api/health`.

**Kết quả kiểm tra:**
- `go test ./...`, `go build ./...`, `go vet ./...` đều thành công.
- Đã chạy API và TUI; TUI hiển thị `API: OK`. Khi API dừng, TUI chuyển `API: OFFLINE`.
- Ctrl+C dừng TUI sạch.

**Lỗi phát hiện cần A xem:** chưa có.

**Việc A cần làm tiếp theo:** bắt đầu Giai đoạn 2 — A2.1 SQLite và migrations, sau đó A2.2 register/login/JWT theo `02-database-auth.md`.

## Handoff Ngày 2 — A→B (Database & Authentication)
**Đã xong:**
- SQLite mở qua `internal/db.Open`; migrations được nhúng, có `schema_migrations` và chạy theo thứ tự trong transaction.
- Bảng `users` có username không phân biệt hoa thường, email tùy chọn, bcrypt hash và thời điểm tạo.
- Register, login, JWT HS256 24 giờ và `GET /api/me` Bearer authentication.
- Lỗi API dùng cấu trúc `{"error":{"code":"...","message":"..."}}`; login sai username và sai password trả cùng lỗi.

**Cách chạy/kiểm tra nhanh:**
```powershell
go mod tidy
go test ./...
go build ./...
go vet ./...
$env:JWT_SECRET = "local-dev-secret-change-this"
go run ./cmd/api
```

**Endpoints:**
- `POST /api/auth/register` nhận `{"username":"alice","email":"","password":"correct-horse-9"}`; thành công trả 201 với `user.id` và `user.username`.
- `POST /api/auth/login` nhận `{"username":"alice","password":"correct-horse-9"}`; thành công trả token và user.
- `GET /api/me` cần header `Authorization: Bearer <token>`; thiếu/sai/hết hạn token trả 401.

Ví dụ PowerShell:
```powershell
$registerBody = @{ username = "alice"; email = ""; password = "correct-horse-9" } | ConvertTo-Json
Invoke-RestMethod -Method Post -Uri http://127.0.0.1:8080/api/auth/register -ContentType "application/json" -Body $registerBody
$loginBody = @{ username = "alice"; password = "correct-horse-9" } | ConvertTo-Json
$login = Invoke-RestMethod -Method Post -Uri http://127.0.0.1:8080/api/auth/login -ContentType "application/json" -Body $loginBody
Invoke-RestMethod -Method Get -Uri http://127.0.0.1:8080/api/me -Headers @{ Authorization = "Bearer $($login.token)" }
```

**Chưa xong / giới hạn đã biết:**
- Tài khoản lưu trong DB `DB_PATH`; catalog chưa dùng database.
- `JWT_SECRET` phải được đặt qua biến môi trường; `.env.example` không tự được nạp.

**Việc B cần làm đầu tiên:**
- Gọi register/login/me từ client, ghi lại lỗi API nếu có và tiếp tục màn hình Login/Register theo plan.

## Handoff Ngày 2 — B→A (API client và TUI xác thực)
**Đã xong:**
- `internal/client.APIClient` có `Register`, `Login`, `Me`; lỗi API có `Code`, `Message`, `StatusCode`.
- Client tự gửi Bearer token khi đã đăng nhập; token được bảo vệ khi health polling và request chạy đồng thời.
- TUI có luồng Login ⇄ Register → Main; mật khẩu được che, xác nhận mật khẩu, tối thiểu 8 ký tự và giới hạn 72 byte được kiểm tra trước khi gọi API.
- Request chạy trong goroutine; kết quả cập nhật UI qua `QueueUpdateDraw`, nút bị khóa trong lúc chờ.
- Token chỉ lưu trong bộ nhớ; Logout xóa token. Main có nút kiểm tra session và đưa về Login khi API trả 401.
- Client có unit test dùng `httptest.Server` cho Register/Login/Me, Bearer header và lỗi API.

**Kiểm tra API thủ công:**
- `GET /api/health` → 200.
- Register → 201; đăng ký trùng → 409.
- Login đúng → 200; sai mật khẩu và username không tồn tại đều → 401 cùng code/message.
- `/api/me` thiếu token → 401; token hợp lệ → 200; token bị sửa → 401.

**Luồng TUI:**
```text
Login ⇄ Register → Login → Main → Logout → Login
```

**Giới hạn hiện tại:**
- Token không được lưu ra đĩa; đóng ứng dụng cần đăng nhập lại.
- Chức năng Main hiện chỉ có kiểm tra session và Logout, chưa có các nghiệp vụ catalog/library/chat.

## Handoff Ngày 4–5 — A→B (Catalog gRPC và REST)
**Đã xong:**
- Catalog dùng SQLite riêng theo `CATALOG_DB_PATH`, mặc định `catalog.db`; migration được ghi trong `schema_migrations` và chỉ áp dụng một lần.
- `seed/manga.json` có 30 manga tự viết, thuộc bốn thể loại: Action, Fantasy, Romance, Slice of Life. Seed dùng `INSERT OR IGNORE` và an toàn khi chạy lại.
- gRPC service `catalog.v1.Catalog` có đúng ba RPC theo đề Version 3.0: `SearchManga`, `GetManga`, `UpdateChapters`; reflection được bật ở `cmd/catalog`.
- Gin giữ gRPC client lazy tới `GRPC_ADDR`; API vẫn khởi động và health vẫn trả 200 khi Catalog chưa chạy.
- REST có JWT bảo vệ: `GET /api/manga`, `GET /api/manga/:id`, `POST /api/admin/manga/:id/release`; `GET /api/genres` trả bốn thể loại seed cố định. Lời gọi gRPC có timeout 3 giây.
- Lỗi gRPC được ánh xạ: NotFound → 404 `not_found`; InvalidArgument → 400 `invalid_request`; Unavailable/DeadlineExceeded → 503 `service_unavailable`.
- `UpdateChapters` chỉ nhận số chương dương lớn hơn số hiện tại; route release cần JWT. Phần phát thông báo UDP sau release thuộc giai đoạn UDP.
- Test dùng `bufconn` và `httptest`, gồm seed/migration, ba RPC, auth REST, phân trang/filter, release, Catalog dừng và health vẫn hoạt động.

**Chạy dịch vụ:**
Mở hai terminal tại thư mục gốc repo:
```powershell
$env:CATALOG_DB_PATH = "catalog.db"
go run ./cmd/catalog
```
```powershell
go run ./cmd/api
```

**Kiểm tra gRPC bằng grpcurl:**
```powershell
grpcurl -plaintext localhost:9092 list
grpcurl -plaintext -d '{"query":"Lanterns","genre":"Fantasy","limit":10,"offset":0}' localhost:9092 catalog.v1.Catalog/SearchManga
grpcurl -plaintext -d '{"id":"manga-001"}' localhost:9092 catalog.v1.Catalog/GetManga
grpcurl -plaintext -d '{"manga_id":"manga-001","total_chapters":43}' localhost:9092 catalog.v1.Catalog/UpdateChapters
```

**REST contract:**
- `GET /api/manga?q=Lanterns&genre=Fantasy&limit=10&offset=0` trả `{ "items": [...], "total": 1, "limit": 10, "offset": 0 }`.
- `GET /api/manga/manga-001` trả đối tượng manga gồm `id`, `title`, `author`, `description`, `status`, `total_chapters`, `cover_url`, `genres`.
- `GET /api/genres` trả `{ "genres": ["Action", "Fantasy", "Romance", "Slice of Life"] }`.
- `POST /api/admin/manga/manga-001/release` nhận `{ "total_chapters": 43 }` và trả manga ID cùng số chương mới.
- `q` bắt buộc; `limit` mặc định 20 và nhận 1–50; `offset` mặc định 0 và không âm. Các endpoint cần `Authorization: Bearer <token>`.

Ví dụ PowerShell sau khi đăng nhập:
```powershell
$loginBody = @{ username = "alice"; password = "correct-horse-9" } | ConvertTo-Json
$login = Invoke-RestMethod -Method Post -Uri http://127.0.0.1:8080/api/auth/login -ContentType "application/json" -Body $loginBody
$headers = @{ Authorization = "Bearer $($login.token)" }
Invoke-RestMethod -Uri "http://127.0.0.1:8080/api/manga?q=Lanterns&genre=Fantasy&limit=10&offset=0" -Headers $headers
Invoke-RestMethod -Uri "http://127.0.0.1:8080/api/manga/manga-001" -Headers $headers
Invoke-RestMethod -Uri "http://127.0.0.1:8080/api/genres" -Headers $headers
Invoke-RestMethod -Method Post -Uri "http://127.0.0.1:8080/api/admin/manga/manga-001/release" -Headers $headers -ContentType "application/json" -Body '{"total_chapters":43}'
```

**Proto contract:**
- Tên RPC xác nhận theo mục F06 của đề Version 3.0. Request/response fields cụ thể được chốt trong `proto/catalog.proto`; stubs đã được sinh và commit vào repo để B không cần cài protoc.

## MH-003B — Developer B to Developer A

The TUI Manga Browser and Details screens use the existing authenticated REST endpoints. Review the integration and CP3 evidence in the [MH-003B handoff](handoffs/MH-003B-handoff.md).

## MH-004A — Developer A to Developer B

The library and reading progress API is ready for PM review. See the [MH-004A handoff](handoffs/MH-004A-handoff.md) for the REST contracts, progress conflict behavior, and live acceptance evidence.

## MH-004B — Personal Library and TCP Synchronization

See the [MH-004B handoff](handoffs/MH-004B-handoff.md) for the entry identity and TCP contracts, reconciliation rules, and CP4 evidence. The [approved Roadmap V2](ROADMAP.md) lists the remaining work.

## MH-005 — UDP Chapter Notifications

Use the [MH-005 handoff](handoffs/MH-005-handoff.md) for the current release authorization, UDP protocol, and CP5 evidence. The MH-003A release example above predates the required admin key. Use the current [release demo](README.md#chapter-notifications-and-protected-release).
