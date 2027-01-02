package setup

import (
	"strings"
	"testing"
)

func TestHookTokenNoteNamesRemoteConfig(t *testing.T) {
	note := hookTokenNoteFor(Endpoint{Host: "collector.example", HTTPPort: 4318})
	for _, want := range []string{"SDF_SERVER_URL", "~/.sdf/config/client.json", "sends nothing", "127.0.0.1", "[::1]"} {
		if !strings.Contains(note, want) {
			t.Errorf("note %q does not mention %q", note, want)
		}
	}
}
