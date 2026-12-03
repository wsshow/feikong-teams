package ssh

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestResolveKnownHostsPathAndLimits(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	path, err := resolveKnownHostsPath("~/.ssh/custom_hosts")
	if err != nil {
		t.Fatal(err)
	}
	if path != filepath.Join(home, ".ssh", "custom_hosts") {
		t.Fatalf("resolved path = %q", path)
	}
	large := filepath.Join(t.TempDir(), "known_hosts")
	file, err := os.Create(large)
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Truncate(maxKnownHostsBytes + 1); err != nil {
		file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := loadHostKeyCallback(large); err == nil {
		t.Fatal("loadHostKeyCallback accepted oversized file")
	}
}

func TestLimitedSSHOutputEnforcesCombinedLimit(t *testing.T) {
	output := &limitedSSHOutput{remaining: 8}
	var wg sync.WaitGroup
	for _, value := range []string{"12345", "abcde"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := output.Write([]byte(value)); err != nil {
				t.Errorf("Write() error = %v", err)
			}
		}()
	}
	wg.Wait()
	data, truncated := output.result()
	if text := string(data); !truncated || (text != "12345abc" && text != "abcde123") {
		t.Fatalf("data = %q, truncated = %v", data, truncated)
	}
}
