package remote

import "testing"

func TestWorkspaceDiagnosticsDoNotAcceptShellInput(t *testing.T) {
	for _, cmd := range []string{"pwd", "cd ../work", "touch file", "uptime; whoami"} {
		if _, ok := DiagnosticCommand(cmd); ok {
			t.Fatal("interactive command accepted for workspace", cmd)
		}
	}
}
