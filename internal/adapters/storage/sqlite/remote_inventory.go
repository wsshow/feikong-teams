package sqlite

import (
	"context"
	"database/sql"
	"fkteams/internal/domain/remote"
)

// OwnerInventory 在一个只读事务内读取管理目录。
func (d *Database) OwnerInventory(ctx context.Context) (remote.OwnerInventory, error) {
	var inventory remote.OwnerInventory
	tx, err := d.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return inventory, err
	}
	defer tx.Rollback()
	inventory.Workspaces, err = workspaceGrants(ctx, tx)
	if err != nil {
		return inventory, err
	}
	inventory.Hosts, err = inventoryRows(ctx, tx, `SELECT h.id,h.address,p.username,p.host_key,p.identity,COALESCE(p.credential_id,'') FROM remote_hosts h
LEFT JOIN remote_read_profiles p ON p.host_id=h.id ORDER BY h.id`, func(rows *sql.Rows, h *remote.ManagedHost) error {
		var user, hostKey, identity sql.NullString
		var credential string
		err := rows.Scan(&h.ID, &h.Address, &user, &hostKey, &identity, &credential)
		if user.Valid {
			h.Profile = &remote.ReadProfile{CredentialID: credential, Username: user.String, HostKey: hostKey.String, Identity: identity.String}
		}
		return err
	})
	if err != nil {
		return inventory, err
	}
	inventory.Credentials, err = inventoryRows(ctx, tx, "SELECT id,fingerprint,version,revoked FROM remote_agent_credentials ORDER BY id", func(rows *sql.Rows, c *remote.AgentCredential) error {
		return rows.Scan(&c.ID, &c.Fingerprint, &c.Version, &c.Revoked)
	})
	if err != nil {
		return inventory, err
	}
	inventory.Managers, err = inventoryRows(ctx, tx, "SELECT username FROM remote_grant_managers ORDER BY username", func(rows *sql.Rows, id *string) error { return rows.Scan(id) })
	if err != nil {
		return inventory, err
	}
	inventory.Keys, err = inventoryRows(ctx, tx, "SELECT id,kind,principal,expires FROM remote_read_keys ORDER BY id", func(rows *sql.Rows, k *remote.ReadKeyInfo) error {
		return rows.Scan(&k.ID, &k.Subject.Kind, &k.Subject.ID, &k.Expires)
	})
	return inventory, err
}

func inventoryRows[T any](ctx context.Context, tx *sql.Tx, query string, scan func(*sql.Rows, *T) error) ([]T, error) {
	rows, err := tx.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	values := []T{}
	for rows.Next() {
		var value T
		if err := scan(rows, &value); err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	return values, rows.Err()
}
