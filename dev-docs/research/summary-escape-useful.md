# Ticket 474: summary-escape có đỏ khi bỏ hành vi

Ghi ngày 2026-12-10. Cây đo là `origin/main` tại `fdb2f1a386f809dd736bc3cff6e455d1ea607b8c`. Worktree tạm `/tmp/sdf-474-measure` ở detached HEAD. Mỗi bản sửa nằm trong worktree đó, rồi `git checkout -- .github/actions/sdf-verify/verify.sh` bỏ nó. `git status --short` sau mỗi lần bỏ là rỗng. Worktree đã xóa. Cây này không giữ file writer đã phá.

Lát cắt là `tests/action/summary_escape.sh`. `TestSummaryEscape` trong `tests/action/action_test.go` chỉ exec script đó. Một lần chạy script là một kết quả. Không chạy `go test`. Không chạy `make test`.

Lệnh, trong worktree tạm.

```bash
bash tests/action/summary_escape.sh
```

Cây chưa sửa in `summary_escape: ok`. stderr rỗng. Mã thoát 0.

## Bỏ phần tóm tắt FAIL

Trong `.github/actions/sdf-verify/verify.sh`, khối ghi `## sdf verify:` và bảng verdict vào `GITHUB_STEP_SUMMARY` được bọc bằng `if false`. `bash -n` thoát 0. `verify.sh` vẫn thoát 1. Script qua kiểm tra mã thoát 1. Hàm `fail` in `no FAIL heading` và thoát 1.

## Bỏ bọc code span của detail

Ô detail của reason không còn đi qua `cell`. Detail được `gsub` để đổi `|`, CR và LF thành dấu cách, rồi in trần, không có backtick. Heading FAIL, hash, commit, hai mã reason và chữ detail vẫn còn. `line one` và `line two` vẫn một hàng. `inert` in `pull request text outside a code span in the summary` vì chữ do pull request kiểm soát nằm ngoài span. `bash -n` thoát 0. Script thoát 1.

## Bỏ bọc code span của lỗi base

`finish` in thông báo lỗi bằng `"$2"`, không qua `md_code`. Nhánh FAIL không đụng chỗ này, vì `finish` được gọi không có message. Với base `x<img/src=y>@paulpham157`, `verify.sh` vẫn thoát 3. Summary vẫn có `## sdf verify: ERROR` và tên base đó. `inert` thất bại trên summary ERROR. `bash -n` thoát 0. Script thoát 1. Số 1 là `exit 1` của hàm `fail`. Số 3 vẫn là mã của `verify.sh`, và script đã kiểm tra số 3 trước khi tới `inert`.

## Kết quả

```
baseline: 0
claim-fail-heading: 1
claim-inert-span: 1
claim-bad-base: 1
task-layer: unchanged
```

File task, luật nhãn `sdf-task:`, và workflow verify không được sửa. Script chấp nhận không bị xóa assertion. Không thêm dạng đề mới.
