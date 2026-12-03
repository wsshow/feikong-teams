package remote

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"strings"
	"unicode"

	domain "fkteams/internal/domain/remote"
	port "fkteams/internal/ports/remote"
)

// ErrVaultKey 表示当前操作无法使用给定解锁材料。
var ErrVaultKey = errors.New("unable to unlock credential")

func vaultCipher(key []byte) (cipher.AEAD, error) {
	if len(key) != 32 || [32]byte(key) == ([32]byte{}) {
		return nil, ErrVaultKey
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}
func vaultContext(p domain.VaultProfile, address string) []byte {
	// 全部字段都是字符串，编码不会失败。绑定登录名、端点和指纹防止密文移植。
	aad, _ := json.Marshal([]string{"fkteams/probe/v1", p.HostID, address, p.Username, p.HostKey, p.Kind, p.HostAlgorithm, p.Revision})
	return aad
}

// SaveLogin 用外部保管的密钥为指定主机创建或轮换实连凭证。
func (p *ManualProbe) SaveLogin(ctx context.Context, profile domain.VaultProfile, login port.ProbeLogin, key []byte) error {
	switch profile.HostAlgorithm {
	case "", "ed25519", "rsa", "ecdsa":
	default:
		return ErrRouteInput
	}
	if !resourceID.MatchString(profile.HostID) || profile.Username == "" || len(profile.Username) > 255 || strings.TrimSpace(profile.Username) != profile.Username || strings.IndexFunc(profile.Username, unicode.IsControl) >= 0 || !validFingerprint(profile.HostKey) || profile.Kind != login.Kind || len(login.Secret) == 0 || len(login.Secret) > 32<<10 || len(login.Passphrase) > 4096 || !p.transport.ValidateLogin(login) {
		return ErrRouteInput
	}
	crypt, err := vaultCipher(key)
	if err != nil {
		return err
	}
	c := p.catalog
	c.mu.Lock()
	defer c.mu.Unlock()
	nodes, err := c.store.RouteNodeFacts(ctx, []string{profile.HostID})
	if err != nil {
		return err
	}
	if len(nodes) != 1 || nodes[0].Address == "" || nodes[0].VaultRevision != profile.Revision {
		return ErrRouteInput
	}
	previous := profile.Revision
	profile.Revision = rand.Text()
	plain := make([]byte, 4, 4+len(login.Secret)+len(login.Passphrase))
	binary.BigEndian.PutUint32(plain, uint32(len(login.Secret)))
	plain = append(plain, login.Secret...)
	plain = append(plain, login.Passphrase...)
	defer clear(plain)
	sealed := crypt.Seal(nil, nil, plain, vaultContext(profile, nodes[0].Address))
	if err := p.vault.SaveSealedLogin(ctx, profile, sealed, sha256.Sum256(key), previous); err != nil {
		return err
	}
	c.invalidateProbe(profile.HostID, "")
	return nil
}

// RemoveLogin 撤销指定修订的托管登录材料，并中止相关验证。
func (p *ManualProbe) RemoveLogin(ctx context.Context, id, revision string) error {
	if !resourceID.MatchString(id) || revision == "" {
		return ErrRouteInput
	}
	c := p.catalog
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := p.vault.DeleteSealedLogin(ctx, id, revision); err != nil {
		return err
	}
	c.invalidateProbe(id, "")
	return nil
}
func (p *ManualProbe) unlockLogin(ctx context.Context, n domain.RouteNodeFacts, key []byte) (port.ProbeLogin, error) {
	var zero port.ProbeLogin
	crypt, err := vaultCipher(key)
	if err != nil {
		return zero, err
	}
	sealed, err := p.vault.SealedLogin(ctx, n.ID, n.VaultRevision)
	if err != nil {
		return zero, err
	}
	profile := domain.VaultProfile{HostID: n.ID, Username: n.Username, HostKey: n.HostKey, Kind: n.VaultKind, HostAlgorithm: n.HostAlgorithm, Revision: n.VaultRevision}
	plain, err := crypt.Open(nil, nil, sealed, vaultContext(profile, n.Address))
	if err != nil || len(plain) < 4 {
		return zero, ErrVaultKey
	}
	size := binary.BigEndian.Uint32(plain)
	if uint64(size) > uint64(len(plain)-4) {
		clear(plain)
		return zero, ErrVaultKey
	}
	return port.ProbeLogin{Kind: n.VaultKind, Secret: plain[4 : 4+size], Passphrase: plain[4+size:]}, nil
}
