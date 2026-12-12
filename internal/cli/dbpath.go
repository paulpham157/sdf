package cli

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"

	"github.com/paulpham157/sdf/internal/store"
)

// summaryMissingHint tells a reader of a database file that does not exist
// where sdf looked. sdf summary still reads it as an empty store and exits
// 0 (docs/outcomes.md); the hint goes to stderr only, so stdout and --json
// are unchanged.
func summaryMissingHint(path string, explicit bool, stderr io.Writer) {
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		return
	}
	abs := store.AbsPath(path)
	if explicit {
		fmt.Fprintf(stderr, "sdf summary: no database at %s yet (from --db); nothing was created. Pass the path sdf serve printed after db=.\n", displayPath(abs))
		return
	}
	fmt.Fprintf(stderr, "sdf summary: no database at %s yet; nothing was created. The default is ~/.sdf/data/sdf-telemetry.sqlite, the same file sdf serve and sdf start write (they print the path after db=). SDF_DB or --db PATH selects another file. An existing sdf-telemetry.sqlite in the current directory is used when neither is set.\n", displayPath(abs))
}
