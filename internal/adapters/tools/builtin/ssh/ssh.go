package ssh

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

const maxKnownHostsBytes int64 = 16 << 20

func loadHostKeyCallback(path string) (ssh.HostKeyCallback, error) {
	resolvedPath, err := resolveKnownHostsPath(path)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(resolvedPath)
	if err != nil {
		return nil, fmt.Errorf("inspect known hosts file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("known hosts path is not a regular file")
	}
	if info.Size() > maxKnownHostsBytes {
		return nil, fmt.Errorf("known hosts file exceeds %d bytes", maxKnownHostsBytes)
	}
	callback, err := knownhosts.New(resolvedPath)
	if err != nil {
		return nil, fmt.Errorf("load known hosts file: %w", err)
	}
	return callback, nil
}

func resolveKnownHostsPath(path string) (string, error) {
	if path == "" || path == "~" || strings.HasPrefix(path, "~/") || strings.HasPrefix(path, `~\`) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("resolve user home directory: %w", err)
		}
		switch {
		case path == "" || path == "~":
			path = filepath.Join(home, ".ssh", "known_hosts")
		default:
			path = filepath.Join(home, path[2:])
		}
	} else if strings.HasPrefix(path, "~") {
		return "", fmt.Errorf("unsupported home directory shorthand in known hosts path")
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolve known hosts path: %w", err)
	}
	return absPath, nil
}

func runCommand(ctx context.Context, client *ssh.Client, shell string, outputLimit int64, monitor io.Writer) ([]byte, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	if client == nil {
		return nil, false, fmt.Errorf("SSH client is not connected")
	}
	if outputLimit < 0 {
		return nil, false, fmt.Errorf("SSH output limit must not be negative")
	}
	session, err := client.NewSession()
	if err != nil {
		return nil, false, err
	}
	defer session.Close()
	output := &limitedSSHOutput{remaining: outputLimit}
	sink := io.MultiWriter(output, monitor)
	session.Stdout = sink
	session.Stderr = sink
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	if err := session.Start(shell); err != nil {
		return nil, false, err
	}
	done := make(chan error, 1)
	go func() {
		done <- session.Wait()
	}()
	select {
	case err := <-done:
		data, truncated := output.result()
		return data, truncated, err
	case <-ctx.Done():
		_ = session.Close()
		data, truncated := output.result()
		return data, truncated, ctx.Err()
	}
}

type limitedSSHOutput struct {
	mu        sync.Mutex
	buffer    bytes.Buffer
	remaining int64
	truncated bool
}

func (output *limitedSSHOutput) Write(data []byte) (int, error) {
	output.mu.Lock()
	defer output.mu.Unlock()
	originalLength := len(data)
	if int64(len(data)) > output.remaining {
		data = data[:output.remaining]
		output.truncated = true
	}
	if len(data) > 0 {
		_, _ = output.buffer.Write(data)
		output.remaining -= int64(len(data))
	}
	return originalLength, nil
}

func (output *limitedSSHOutput) result() ([]byte, bool) {
	output.mu.Lock()
	defer output.mu.Unlock()
	return bytes.Clone(output.buffer.Bytes()), output.truncated
}
