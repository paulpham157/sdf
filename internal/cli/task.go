package cli

import (
	"fmt"
	"io"
)

// cmdTaskGone is the whole of sdf task. declare and show are gone with it.
// Stderr says the command is gone and does not suggest declaring a task.
func cmdTaskGone(stderr io.Writer) int {
	fmt.Fprintln(stderr, "sdf task: this command is gone. It no longer declares or shows a task.")
	return 2
}
