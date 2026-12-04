package sqlite

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fkteams/internal/domain/event"
	"fkteams/internal/domain/remote"
	port "fkteams/internal/ports/remote"
	"io"
	"os"
	"path/filepath"
	"runtime"
)

const savedLoginSchema = `CREATE TABLE remote_host_trust(host_id TEXT PRIMARY KEY REFERENCES remote_hosts(id) ON DELETE CASCADE, fingerprint TEXT NOT NULL);
 CREATE TABLE remote_saved_logins (
 host_id TEXT NOT NULL REFERENCES remote_hosts(id) ON DELETE CASCADE,
 owner TEXT NOT NULL, username TEXT NOT NULL, host_key TEXT NOT NULL, sealed BLOB NOT NULL,
 PRIMARY KEY(host_id,owner));
 CREATE TRIGGER forget_login_on_address AFTER UPDATE OF address ON remote_hosts
 WHEN OLD.address<>NEW.address BEGIN DELETE FROM remote_saved_logins WHERE host_id=NEW.id; DELETE FROM remote_host_trust WHERE host_id=NEW.id; END;
 PRAGMA user_version=17;`

// 文件只在第一次保存时创建。硬链接原子发布，其他进程不会看到未写完的密钥。
func (d *Database) loginCipher(create bool) (cipher.AEAD, error) {
	orig, err := os.Lstat(d.loginKeyPath)
	if errors.Is(err, os.ErrNotExist) && create {
		tmp, e := os.CreateTemp(filepath.Dir(d.loginKeyPath), ".ssh-key-*")
		if e != nil {
			return nil, e
		}
		defer os.Remove(tmp.Name())
		var key [32]byte
		rand.Read(key[:])
		_, e = tmp.Write(key[:])
		clear(key[:])
		if e == nil {
			e = tmp.Sync()
		}
		closeErr := tmp.Close()
		if e = errors.Join(e, closeErr); e != nil {
			return nil, e
		}
		if e = os.Link(tmp.Name(), d.loginKeyPath); e != nil && !errors.Is(e, os.ErrExist) {
			return nil, e
		}
		orig, err = os.Lstat(d.loginKeyPath)
	}
	if err != nil {
		return nil, err
	}
	if !orig.Mode().IsRegular() || orig.Size() != 32 || runtime.GOOS != "windows" && orig.Mode().Perm()&0077 != 0 {
		return nil, errors.New("invalid saved login key file")
	}
	file, err := os.Open(d.loginKeyPath)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	st, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !os.SameFile(orig, st) {
		return nil, errors.New("invalid saved login key file")
	}
	var key [32]byte
	defer clear(key[:])
	if _, err = io.ReadFull(file, key[:]); err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}
func loginContext(h remote.Host, owner, user, pin string) []byte {
	b, _ := json.Marshal([]string{"fkteams/saved-login/v1", h.ID, h.Address, owner, user, pin})
	return b
}

// SaveBrowserPassword 将已通过 SSH 验证的密码按用户和端点加密保存。
func (d *Database) SaveBrowserPassword(ctx context.Context, h remote.Host, user, pin string, password []byte) error {
	actor := port.AdminAuditActor(ctx)
	if actor.Kind != "user" {
		return port.ErrDenied
	}
	crypt, err := d.loginCipher(true)
	if err != nil {
		return err
	}
	sealed := crypt.Seal(nil, nil, password, loginContext(h, actor.ID, user, pin))
	return d.changeResource(ctx, event.ActionRemoteRememberLogin, h.ID, nil, `INSERT INTO remote_saved_logins(host_id,owner,username,host_key,sealed)
 SELECT id,?,?,?,? FROM remote_hosts WHERE id=? AND address=?
 ON CONFLICT(host_id,owner) DO UPDATE SET username=excluded.username,host_key=excluded.host_key,sealed=excluded.sealed`, actor.ID, user, pin, sealed, h.ID, h.Address)
}

// BrowserPassword 只向原用户解密当前主机和地址绑定的登录材料。
func (d *Database) BrowserPassword(ctx context.Context, h remote.Host) (string, string, []byte, error) {
	actor := port.AdminAuditActor(ctx)
	if actor.Kind != "user" {
		return "", "", nil, port.ErrDenied
	}
	var user, pin string
	var sealed []byte
	err := d.db.QueryRowContext(ctx, `SELECT username,host_key,sealed FROM remote_saved_logins JOIN remote_hosts ON id=host_id WHERE id=? AND address=? AND owner=?`, h.ID, h.Address, actor.ID).Scan(&user, &pin, &sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", nil, os.ErrNotExist
	}
	if err != nil {
		return "", "", nil, err
	}
	crypt, err := d.loginCipher(false)
	if err != nil {
		return "", "", nil, err
	}
	plain, err := crypt.Open(nil, nil, sealed, loginContext(h, actor.ID, user, pin))
	return user, pin, plain, err
}

// ForgetBrowserPassword 删除当前所有者为此主机保存的登录密码。
func (d *Database) ForgetBrowserPassword(ctx context.Context, id string) error {
	actor := port.AdminAuditActor(ctx)
	if actor.Kind != "user" {
		return port.ErrDenied
	}
	return d.changeResource(ctx, event.ActionRemoteForgetLogin, id, nil, "DELETE FROM remote_saved_logins WHERE host_id=? AND owner=?", id, actor.ID)
}

// TrustBrowserHost 保存连接实际验证过的主机指纹，拒绝并发替换。
func (d *Database) TrustBrowserHost(ctx context.Context, h remote.Host, pin string) error {
	r, err := d.db.ExecContext(ctx, `INSERT INTO remote_host_trust(host_id,fingerprint) SELECT id,? FROM remote_hosts WHERE id=? AND address=?
 ON CONFLICT(host_id) DO UPDATE SET fingerprint=excluded.fingerprint WHERE fingerprint=excluded.fingerprint`, pin, h.ID, h.Address)
	if err != nil {
		return err
	}
	n, err := r.RowsAffected()
	if err == nil && n != 1 {
		return port.ErrDenied
	}
	return err
}
