package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"fkteams/internal/domain/remote"
	port "fkteams/internal/ports/remote"
)

// OwnerInventory 在一个只读事务内读取管理目录。
func (d *Database) OwnerInventory(ctx context.Context) (remote.OwnerInventory, error) {
	var inventory remote.OwnerInventory
	tx, err := d.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return inventory, err
	}
	defer tx.Rollback()
	policy := &inventory.JobPolicy
	if err := tx.QueryRowContext(ctx, "SELECT parallel,quota,revision FROM remote_job_policy WHERE id=1").Scan(&policy.Parallel, &policy.Quota, &policy.Revision); err != nil {
		return inventory, err
	}
	inventory.Editors, err = inventoryRows(ctx, tx, "SELECT workspace_id,principal FROM remote_edit_grants ORDER BY workspace_id,principal", func(rows *sql.Rows, g *remote.EditorGrant) error { return rows.Scan(&g.Workspace, &g.User) })
	if err != nil {
		return inventory, err
	}
	inventory.Routes, err = storedRoutes(ctx, tx, "")
	if err != nil {
		return inventory, err
	}
	inventory.Workspaces, err = workspaceGrants(ctx, tx)
	if err != nil {
		return inventory, err
	}
	inventory.Hosts, err = inventoryRows(ctx, tx, `SELECT h.id,h.address,p.username,p.host_key,p.identity,COALESCE(p.credential_id,''),COALESCE(l.username,'') FROM remote_hosts h LEFT JOIN remote_saved_logins l ON l.host_id=h.id AND l.owner=?
LEFT JOIN remote_read_profiles p ON p.host_id=h.id ORDER BY h.id`, func(rows *sql.Rows, h *remote.ManagedHost) error {
		var user, hostKey, identity sql.NullString
		var credential string
		err := rows.Scan(&h.ID, &h.Address, &user, &hostKey, &identity, &credential, &h.SavedUser)
		if user.Valid {
			h.Profile = &remote.ReadProfile{CredentialID: credential, Username: user.String, HostKey: hostKey.String, Identity: identity.String}
		}
		return err
	}, port.AdminAuditActor(ctx).ID)
	if err != nil {
		return inventory, err
	}
	inventory.Credentials, err = inventoryRows(ctx, tx, "SELECT id,fingerprint,version,revoked FROM remote_agent_credentials ORDER BY id", func(rows *sql.Rows, c *remote.AgentCredential) error {
		return rows.Scan(&c.ID, &c.Fingerprint, &c.Version, &c.Revoked)
	})
	if err != nil {
		return inventory, err
	}
	inventory.VaultProfiles, err = inventoryRows(ctx, tx, "SELECT host_id,username,host_key,kind,host_algorithm,revision FROM remote_probe_vault ORDER BY host_id", func(r *sql.Rows, p *remote.VaultProfile) error {
		return r.Scan(&p.HostID, &p.Username, &p.HostKey, &p.Kind, &p.HostAlgorithm, &p.Revision)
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

func inventoryRows[T any](ctx context.Context, tx *sql.Tx, query string, scan func(*sql.Rows, *T) error, args ...any) ([]T, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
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

// RouteNodeFacts 按输入顺序读取同一快照中的所有节点，保留重复或缺失节点供诊断。
func (d *Database) RouteNodeFacts(ctx context.Context, ids []string) ([]remote.RouteNodeFacts, error) {
	payload, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	rows, err := d.db.QueryContext(ctx, `SELECT node.value,COALESCE(h.address,''),COALESCE(v.host_key,p.host_key,''),
 COALESCE(c.fingerprint,p.identity,''),CASE WHEN v.host_id IS NULL THEN COALESCE(c.revoked,0) ELSE 0 END,COALESCE(v.username,p.username,''),COALESCE(p.credential_id,''),COALESCE(v.revision,''),COALESCE(v.kind,''),COALESCE(v.host_algorithm,''),COALESCE(c.version,0), COALESCE(p.host_key,''), COALESCE(m.route_id,''),COALESCE(t.fingerprint,'')
 FROM json_each(?) node LEFT JOIN remote_hosts h ON h.id=node.value LEFT JOIN remote_host_trust t ON t.host_id=h.id
 LEFT JOIN remote_read_profiles p ON p.host_id=h.id
 LEFT JOIN remote_agent_credentials c ON c.id=p.credential_id LEFT JOIN remote_probe_vault v ON v.host_id=h.id
 LEFT JOIN remote_route_members m ON m.host_id=h.id AND m.role='target' ORDER BY node.key`, string(payload))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]remote.RouteNodeFacts, 0, len(ids))
	for rows.Next() {
		var n remote.RouteNodeFacts
		if err := rows.Scan(&n.ID, &n.Address, &n.HostKey, &n.Identity, &n.Revoked, &n.Username, &n.CredentialID, &n.VaultRevision, &n.VaultKind, &n.HostAlgorithm, &n.CredentialVersion, &n.ReadHostKey, &n.FileRoute, &n.BrowserHostKey); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}
