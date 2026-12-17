# e2b-tools-proof

Head `56b989750d22ce2d0aadd1bda27f4ad370c90765`.

| Criterion | Result | File |
| --- | --- | --- |
| Before confirm, `sdf verify --decision` on a hypothesis prints `decision: inactive` and exits 1. | shown | `verify/confirm/confirm-before/stdout.txt` prints `decision: inactive`. `verify/confirm/confirm-before/exit-code.txt` ends with `1`. |
| After `sdf decision confirm --id` on that same id, the same verify prints `decision: active` and exits 0 when no trust line is `green`. | shown | `verify/confirm/confirm-after/stdout.txt` prints `decision: active` and has no `green` trust line. `verify/confirm/confirm-after/exit-code.txt` ends with `0`. |
| An unconfirmed hypothesis stays inactive. | shown | `verify/confirm/confirm-unconfirmed/stdout.txt` prints `decision: inactive` for `open`. `verify/confirm/confirm-unconfirmed/exit-code.txt` ends with `1`. |
| A retracted id stays inactive, and a superseded id stays inactive. | shown | `verify/confirm/confirm-closed/stdout.txt` lists `old` as `retracted` and `aged` as `superseded by newer`, then prints `decision: inactive` for both. `verify/confirm/confirm-closed/exit-code.txt` ends with `1` and `1`. |
| `docs/verify.md` states that an owner confirm makes that same hypothesis id active for `sdf verify`, and that a retracted or superseded id stays inactive. | shown | `verify/confirm/confirm-doc/stdout.txt` is that sentence. `verify/confirm/confirm-doc/exit-code.txt` is `0`. |

`red.txt`: `CGO_ENABLED=0 go test ./internal/cli/ -count=1 -run 'TestVerifyOwnerConfirm|TestVerifyDocOwnerConfirm'` exited 1. The line that matters is `unrecognized arguments: confirm`.

`green.txt`: `CGO_ENABLED=0 go test ./internal/cli/ -count=1 -run 'TestVerifyOwnerConfirm|TestVerifyDocOwnerConfirm'` at `56b989750d22ce2d0aadd1bda27f4ad370c90765` exited 0. The line that matters is `ok  	github.com/paulpham157/sdf/internal/cli	1.540s`.
