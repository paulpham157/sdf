package cli_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"

	"github.com/paulpham157/sdf/internal/cli"
	"github.com/paulpham157/sdf/internal/decision"
)

func TestMain(m *testing.M) {
	cli.SetIdentityRunner(func(context.Context, string, ...string) ([]byte, error) {
		return nil, errors.New("identity lookup disabled in tests")
	})
	decision.SetOSUserLookup(func() (string, error) {
		return "", errors.New("os user disabled in tests")
	})
	// Clear any developer SDF_LEDGER and point HOME and XDG_DATA_HOME at
	// temporary directories before a test can resolve the ledger.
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
