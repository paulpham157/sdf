# Lite và server dùng chung: các khoảng trống trước khi code

Ghi chú nghiên cứu, ngày 2026-12-10. Chỉ đọc. Không sửa mã, không commit, không merge, không push, không bình luận GitHub.

Nguồn code và docs: `origin/main` của `paulpham157/sdf`, commit `e44b91c08d02dced96437f072f8308b865ff3ced`. Worker `lite-275` đọc worktree khách `/home/user/orca/workspaces/sdf-core/lite-275`, nhánh `e2b-worker/lite-275`, cùng SHA, không commit mới. Fetch về worktree điều phối xác nhận `HEAD` và `e2b/e2b-worker/lite-275` cùng SHA, diff rỗng, không có `sk-`, `ghp_`, hay `CLOUDFLARE_API_TOKEN=`. Không merge.

Quyết định dưới đây là của chủ repo, đã chốt cho lần nghiên cứu này. Thân [ticket 275](https://github.com/paulpham157/sdf/issues/275) và [ticket 277](https://github.com/paulpham157/sdf/issues/277) trên GitHub, cùng bình luận ngày 2026-12-03, vẫn còn menu (a) (b) (c) và nhãn chờ chọn. Ghi chú nghiên cứu cùng ngày, trước quyết định lite/client, ghi nhận menu đó còn mở. File này không chọn lại menu đó. Menu đó là lịch sử.

## Quyết định đã chốt

- Người cài bản lite hoặc client thì không cài thêm một server sdf đầy đủ.
- Một mình dùng thì cài lite.
- Nhiều người dùng chung một server. Đó là đường của ticket 277.
- Không có SPEC. Ghi chú này không implement.

## Bốn sự thật trong code

### Hook chỉ gửi tin cậy tới loopback

Git hook không có URL nào ngoài loopback hẹp. `hookLogsURL` trong `internal/setup/githook.go` chỉ nhận host rỗng, `localhost`, `127.0.0.1`, hoặc `::1`. Host khác trả lỗi `git hooks only post to loopback`. `127.0.0.2` không nằm trong tập này.

Session hook vẫn có thể POST tới URL đã ghi, nhưng token chỉ đi khi `loopbackURL` trong `internal/setup/sessionhook.go` đúng: scheme `http`, host `localhost` hoặc `net.IP.IsLoopback` (cả `127.0.0.0/8` và `::1`). `hookTokenShFor` để `sdf_auth` rỗng khi URL không đạt. `docs/receiver.md`, mục “Hooks and the token”, ghi token chỉ tới `localhost`, `127.0.0.0/8`, hoặc `::1`, vì hook dùng HTTP thường. `sdf init AGENT --host` với host khác thì session hook không đọc và không gửi token.

`docs/receiver.md` còn nói `sdf serve` từ chối `Host` không loopback. `httphost.Allowed` (`internal/httphost/host.go`) luôn cho `localhost`, `127.0.0.1`, và `::1`, và còn cho tên mà tiến trình được bảo bind, để `--ui-addr` không loopback vẫn chạy. Bộ lọc `Host` không phải auth.

### Bearer là một secret dùng chung

`authorizedBearer` trong `internal/server/auth.go` so header `Bearer` với đúng một `s.Token`, bằng `bearerMatches` và so sánh thời gian hằng. Không có danh sách người, principal, hay ACL. `requiresAuth` chỉ áp cho POST tới `writePaths`: `/v1/traces`, `/v1/metrics`, `/v1/logs`, `/v1/sessions`. Token rỗng thì receiver mở (`requiresAuth` trả false, `authorizedBearer` trả true). `resolveServeOTLPToken` trong `internal/cli/otlp_token.go` đọc một giá trị từ `--otlp-token`, `--otlp-token-file`, `SDF_OTLP_TOKEN`, hoặc `SDF_OTLP_TOKEN_FILE`. Hook đọc cùng hai biến môi trường đó.

### Redact nằm trong Store.Insert, sau khi agent đã gửi

`Store.Insert` (`internal/store/store.go`) gọi `record.RedactWith` trước khi ghi. `record.Redact` (`internal/record/redact.go`) chạy trước khi lưu, sau khi nhận. Đường HTTP giải mã rồi mới `insertRecords` (`internal/server/http.go`). Đường gRPC cũng vậy (`internal/server/grpc.go`). Không có redact trên hook hay trên exporter trước POST. Nội dung prompt, tool, và error đã rời máy trong body OTLP.

### Postgres chỉ được nói khi có SDF trung tâm

Mục 5 trong phần phased plan của `docs/design/storage-concurrency.md`: Postgres hoặc server khác chỉ là backend tùy chọn nếu SDF trung tâm nhiều người được chọn dưới issue 275. Không phải mặc định local. Hàng đợi bền, nếu dịch vụ trung tâm đó tồn tại, đứng trước nó theo issue 277, và không được thêm vào đường insert local. Store mở SQLite. `docs/adr` không có quyết định Postgres. Các dòng Postgres trong `docs/outcomes.md` là ví dụ decision, không phải backend.

## Bốn khoảng trống, phải có lời giải trước khi code

### 1. Auth từng người

Cơ chế hiện tại là một `Server.Token` chung. Nhiều người dùng một server mà không chia cùng một secret thì chưa có chỗ để mỗi người chứng thực riêng, và chưa có chỗ gắn bản ghi với người đó. File: `internal/server/auth.go`, `internal/cli/otlp_token.go`.

### 2. Redact chạy ở đâu trên đường tới server dùng chung

Redact chỉ chạy trong `Store.Insert` trên máy nhận, sau khi giải mã OTLP. Redact local hiện tại không chạy trước khi dữ liệu rời máy. Trước khi code phải chốt redact chạy ở đâu trên máy gửi. File: `internal/store/store.go`, `internal/server/http.go`, `internal/record/redact.go`.

### 3. Hook tới server không loopback

Git hook không có đường đó: `hookLogsURL` trả lỗi. Session hook có đường POST (`internal/setup/setup.go` ghi `http://host:port` vào exporter), nhưng token bị bỏ và hook báo host không loopback. Trước khi code phải chốt đường hook và exporter tới server chung. File: `internal/setup/githook.go`, `internal/setup/sessionhook.go`.

### 4. Lite cài gì, server cài gì

Chỉ có một binary. `sdf install` (`cmdInstall` trong `internal/cli/install.go`) tạo `~/.sdf/{bin,config,log,data}`, copy binary này, không start daemon, rồi bảo chạy `sdf start`. Không có gói lite hay gói client tách khỏi server. Repo không có sản phẩm tên lite. `storage-paths-lite.ts` trong comment của `internal/setup/qwen.go` là file của Qwen, không phải bản cài SDF.

Đối quyết định đã chốt: lite cho một người không được kèm server đầy đủ. Nhiều người dùng một server đi theo ticket 277, hàng đợi bền đứng trước SDF trung tâm, không nhét vào đường insert local. Trước khi code phải chốt ranh giới cài lite và cài server. File: `internal/cli/install.go`, `README.md`, `docs/design/storage-concurrency.md`.
