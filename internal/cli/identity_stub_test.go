package cli_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/paulpham157/sdf/internal/cli"
	"github.com/paulpham157/sdf/internal/decision"
)

func TestMain(m *testing.M) {
	// post-commit runs this binary as `sdf hook emit`. Without this, the
	// first argument is `hook`, Go leaves -test.run at .*, and the suite
	// starts again inside git commit.
	if len(os.Args) > 1 && !strings.HasPrefix(os.Args[1], "-test.") {
		os.Exit(cli.Main(os.Args[1:]))
	}
	cli.SetIdentityRunner(func(context.Context, string, ...string) ([]byte, error) {
		return nil, errors.New("identity lookup disabled in tests")
	})
	decision.SetOSUserLookup(func() (string, error) {
		return "", errors.New("os user disabled in tests")
	})
	// Clear any developer SDF_LEDGER and point HOME and XDG_DATA_HOME at
	// temporary directories before a test can resolve the ledger. SDF_DB
	// would override the implicit store, so the baseline is unset; a test
	// that needs it uses t.Setenv.
	os.Unsetenv("SDF_DB")
	for _, key := range []string{"SDF_SERVER_URL", "SDF_TOKEN_FILE", "SDF_CA_FILE", "SDF_SPKI_PIN"} {
		os.Unsetenv(key)
	}
	isolateCLILedger()
	code := m.Run()
	if err := cleanupCLILedger(); err != nil {
		fmt.Fprintf(os.Stderr, "cli tests: %v\n", err)
		if code == 0 {
			code = 1
		}
	}
	os.Exit(code)
}

// TestHookEmitOnTheTestBinaryDoesNotRerunTheSuite is the post-commit path.
// The installed hook execs this binary with `hook` first. That must run
// sdf hook emit and return. A missing dispatch leaves -test.run at .* and
// the suite starts again.
func TestHookEmitOnTheTestBinaryDoesNotRerunTheSuite(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "hook", "emit", "--help")
	out, err := cmd.CombinedOutput()
	if ctx.Err() == context.DeadlineExceeded {
		t.Fatalf("test binary re-ran the suite: %s", out)
	}
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(string(out), "usage: sdf hook emit") {
		t.Fatalf("%s", out)
	}
}
