package remote

import "testing"

func TestSharedShellCommandsStayWithinInteractiveHost(t *testing.T) {
	for _, name := range []string{"cd ../work dir", "pwd", "ls -la"} {
		if _, ok := DiagnosticCommand(name); ok {
			t.Fatal("interactive command accepted for workspace", name)
		}
		if _, ok := SharedShellCommand(name); !ok {
			t.Fatal("shared command rejected", name)
		}
	}
	for _, name := range []string{"cd ", "cd a\nb", "cd a;b", "cd a\x1b", "ls --unknown"} {
		if _, ok := SharedShellCommand(name); ok {
			t.Fatal("invalid shared command accepted", name)
		}
	}
}
