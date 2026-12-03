package remote

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strings"
	"time"

	domain "fkteams/internal/domain/remote"
	port "fkteams/internal/ports/remote"
)

const readKeyPrefix = "fkread_"

// IsReadKey 判断凭据是否使用远程只读凭据的独立命名空间。
func IsReadKey(token string) bool { return strings.HasPrefix(token, readKeyPrefix) }

// IssueReadKey 签发具有独立身份与有效期的只读凭据，明文仅交给本机管理员一次。
func (c *Catalog) IssueReadKey(ctx context.Context, id string, p domain.Principal, ttl time.Duration) (string, error) {
	if !resourceID.MatchString(id) || !validPrincipal(p) || (p.Kind != "user" && p.Kind != "client") || ttl < time.Second {
		return "", errors.New("invalid read credential identity or lifetime")
	}
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return "", err
	}
	digest := sha256.Sum256(secret[:])
	if err := c.store.CreateReadKey(ctx, id, p, digest[:], time.Now().Add(ttl).Unix()); err != nil {
		return "", err
	}
	return readKeyPrefix + base64.RawURLEncoding.EncodeToString(secret[:]), nil
}

// RevokeReadKey 撤销指定凭据，保留主体其他凭据和工作空间授权。
func (c *Catalog) RevokeReadKey(ctx context.Context, id string) error {
	return c.store.DeleteReadKey(ctx, id)
}

// ReadKeyPrincipal 验证只读凭据并解析其主体。
func (c *Catalog) ReadKeyPrincipal(ctx context.Context, token string) (domain.Principal, error) {
	var zero domain.Principal
	if !IsReadKey(token) || len(token) != len(readKeyPrefix)+43 {
		return zero, port.ErrDenied
	}
	secret, err := base64.RawURLEncoding.Strict().DecodeString(token[len(readKeyPrefix):])
	if err != nil || len(secret) != 32 {
		return zero, port.ErrDenied
	}
	digest := sha256.Sum256(secret)
	return c.store.ReadKeyPrincipal(ctx, digest[:], time.Now().Unix())
}
