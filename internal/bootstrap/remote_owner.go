package bootstrap

import (
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
)

// 在应用目录锁内轮换本次服务的所有者凭据。原子替换避免跟随旧文件符号链接。
func rotateRemoteOwner(appDir string) ([32]byte, error) {
	var zero [32]byte
	dir := filepath.Join(appDir, "data")
	info, err := os.Lstat(dir)
	if err != nil {
		return zero, err
	}
	if !info.IsDir() {
		return zero, errors.New("expected private data directory")
	}
	file, err := os.CreateTemp(dir, ".remote-owner-*")
	if err != nil {
		return zero, err
	}
	defer os.Remove(file.Name())
	token := rand.Text()
	_, writeErr := file.WriteString(token)
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return zero, err
	}
	if err := os.Rename(file.Name(), filepath.Join(dir, "remote-owner.key")); err != nil {
		return zero, err
	}
	return sha256.Sum256([]byte(token)), nil
}
