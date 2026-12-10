# Thử export recall, ticket 284

Ghi ngày 2026-12-10. Chỉ chạy thử trên máy này. Không sửa worktree, không commit, không push, không gọi judge.

Nguồn lệnh: worktree `/Users/paulpham157/orca/workspaces/sdf-core/research-decision-human`, HEAD `2884fd3`. Đã `git fetch origin`. `origin/main` lúc fetch là `e44b91c`. Phần `cmd/sdf-recall` và `docs/recall.md` không khác giữa HEAD và `origin/main`.

## Lệnh

```bash
go run ./cmd/sdf-recall --export-sessions /tmp/sdf-recall-trial-284 --db /Users/paulpham157/.sdf/data/sdf-telemetry.sqlite --limit 50
```

Không truyền `--content`. Không chạy `--propose-sessions`. Không chạy `--score-review`. Thư mục xuất chưa tồn tại trước lệnh; công cụ tự tạo, mode `0700`.

Mã thoát: **0**. stderr rỗng.

## Kết quả xuất

Số file phiên (`session-*.json`): **21**. Manifest liệt kê cùng 21 phiên. Cờ `content` trong manifest: **false**.

Giới hạn lệnh là 50. Store có 21 `session_id` khác nhau, nên thư mục có 21 file phiên.

Thư mục xuất nằm dưới `/tmp` (`/tmp/sdf-recall-trial-284`). Không được commit thư mục này. Không xóa gì trong `~/.sdf`.

## Đếm SQL (chỉ đọc)

Database: `/Users/paulpham157/.sdf/data/sdf-telemetry.sqlite`, mở `mode=ro`. Không đọc cột `body`.

| Câu | Số |
| --- | --- |
| `SELECT COUNT(*) FROM records` | 9226 |
| `SELECT COUNT(DISTINCT session_id) FROM records` | 21 |
| `SELECT COUNT(*) FROM records WHERE body IS NOT NULL AND length(body) > 0` | 0 |

## Quy tắc abstain

`docs/recall.md`, mục Real sessions: model phải abstain khi case không có body. Câu quyết định phải là một đoạn đúng nằm trong body của một lượt.

Lần thử này cờ `content` là false và số body khác rỗng trong store là 0, nên case xuất ra không có body. Judge phải abstain.

## Lần thử trên sandbox, 2026-12-10

Worktree điều phối: `/Users/paulpham157/orca/workspaces/sdf-core/e2b-284-recall-trial`. `git fetch origin` xong, HEAD và `origin/main` cùng `e44b91c08d02dced96437f072f8308b865ff3ced`. Guest được seed từ commit đó, không dùng checkout `/Users/paulpham157/Downloads/softwaredecisionfabric/sdf-core`.

Một worker trong guest chỉ đọc `docs/recall.md` và harness. Không sửa file, không commit. Nhánh `e2b-worker/recall-docs` fetch về đúng SHA đó. `git diff HEAD...e2b/e2b-worker/recall-docs` rỗng. Quét `sk-`, `ghp_`, `CLOUDFLARE_API_TOKEN=` không có gì. `git merge --ff-only` báo already up to date. Không chạy lại test vì cây không đổi.

Worker xác nhận:

- Lệnh export không có `--content` nằm ở `docs/recall.md` mục Real sessions, dòng 473, và `exportSessions` trong `internal/decision/recall/live/sessions.go`. Body bị bỏ trừ khi có `--content`.
- Judge phải abstain khi không có body. `SystemPrompt` và `validateProposal` trong `internal/decision/recall/corpus/propose.go` trả lỗi `a redacted session must abstain` nếu `content` là false mà proposal không abstain. `TestProposeReviewAndScore` trong `corpus_test.go` kỳ vọng proposal đó invalid.

### Lệnh trên máy này

```bash
go run ./cmd/sdf-recall --export-sessions <thư mục tạm dưới /tmp> --db /Users/paulpham157/.sdf/data/sdf-telemetry.sqlite --limit 50
```

Không truyền `--content`. Không chạy `--propose-sessions`, `--score-review`, hay judge. Database không rời máy. Không in body, prompt, hay token.

Mã thoát: **0**. stderr rỗng. Thư mục xuất đã xóa sau khi đếm. Stdout mặc định gồm markdown và JSON của manifest (tên file và session id, không có body). Stdout được ghi ra file rồi xóa, không in.

### Kết quả, cùng lúc với export

Số file: **25** (24 file `session-*.json` cộng `manifest.json`). Manifest liệt kê **24** phiên. Cờ `content`: **false**.

| Câu | Số |
| --- | --- |
| `SELECT COUNT(*) FROM records` | 10156 |
| `SELECT COUNT(DISTINCT session_id) FROM records WHERE session_id IS NOT NULL AND session_id != ''` | 24 |
| `SELECT COUNT(*) FROM records WHERE body IS NOT NULL AND body != ''` | 0 |

Giới hạn lệnh là 50. Store lúc đó có 24 `session_id`, nên thư mục có 24 file phiên.

Vài phút sau, store vẫn đang nhận telemetry. Đếm lại chỉ bằng `COUNT`: 10215 record, `COUNT(DISTINCT session_id)` là 24, `length(body) > 0` là 0. Không đọc cột `body`.

Cờ `content` là false và không có body khác rỗng, nên judge phải abstain. Lần này không gọi judge.

Sandbox `ibjq9u5q5e3nxu0gnb7ix` đã xóa. `e2b sandbox list` không còn id này.
