package sqlite

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"slices"

	"fkteams/internal/domain/event"
	"fkteams/internal/domain/remote"
	port "fkteams/internal/ports/remote"
)

const remoteRouteSchema = `
CREATE TABLE remote_routes(id TEXT PRIMARY KEY, revision TEXT NOT NULL,max_jumps INTEGER NOT NULL CHECK(max_jumps BETWEEN 0 AND 32));
CREATE TABLE remote_route_members(
 route_id TEXT NOT NULL REFERENCES remote_routes(id) ON DELETE CASCADE,
 host_id TEXT NOT NULL REFERENCES remote_hosts(id) ON DELETE RESTRICT,
 role TEXT NOT NULL CHECK(role IN ('jump','target')), position INTEGER NOT NULL,
 PRIMARY KEY(route_id,host_id), UNIQUE(route_id,role,position));
CREATE UNIQUE INDEX remote_host_route ON remote_route_members(host_id) WHERE role='target';
PRAGMA user_version=9;`

type routeQuery interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func storedRoutes(ctx context.Context, q routeQuery, id string) ([]remote.Route, error) {
	rows, err := q.QueryContext(ctx, `SELECT r.id,r.revision,r.max_jumps,m.role,m.host_id FROM remote_routes r
 JOIN remote_route_members m ON m.route_id=r.id WHERE (?='' OR r.id=?) ORDER BY r.id,m.role,m.position`, id, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	routes := []remote.Route{}
	for rows.Next() {
		var id, version, role, host string
		var limit int
		if err := rows.Scan(&id, &version, &limit, &role, &host); err != nil {
			return nil, err
		}
		if len(routes) == 0 || routes[len(routes)-1].ID != id {
			routes = append(routes, remote.Route{ID: id, Revision: version, MaxJumps: limit, Prefix: []string{}, Targets: []string{}})
		}
		r := &routes[len(routes)-1]
		if role == "jump" {
			r.Prefix = append(r.Prefix, host)
		} else {
			r.Targets = append(r.Targets, host)
		}
	}
	return routes, rows.Err()
}

// Route 读取指定路线的一致快照。
func (d *Database) Route(ctx context.Context, id string) (remote.Route, error) {
	routes, err := storedRoutes(ctx, d.db, id)
	if err != nil {
		return remote.Route{}, err
	}
	if len(routes) != 1 {
		return remote.Route{}, sql.ErrNoRows
	}
	return routes[0], nil
}

// SaveRoute 原子保存配置、主机绑定和变更审计。
func (d *Database) SaveRoute(ctx context.Context, r remote.Route, expected string) error {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := saveRouteTx(ctx, tx, r, expected); err != nil {
		return err
	}
	return tx.Commit()
}

func saveRouteTx(ctx context.Context, tx *sql.Tx, r remote.Route, expected string) error {
	var err error
	if expected == "" {
		_, err = tx.ExecContext(ctx, "INSERT INTO remote_routes VALUES(?,?,?)", r.ID, r.Revision, r.MaxJumps)
	} else {
		var res sql.Result
		res, err = tx.ExecContext(ctx, "UPDATE remote_routes SET revision=?,max_jumps=? WHERE id=? AND revision=?", r.Revision, r.MaxJumps, r.ID, expected)
		if err == nil {
			count, e := res.RowsAffected()
			if e != nil {
				return e
			}
			if count != 1 {
				return port.ErrDenied
			}
			_, err = tx.ExecContext(ctx, "DELETE FROM remote_route_members WHERE route_id=?", r.ID)
		}
	}
	if err != nil {
		return err
	}
	for _, group := range []struct {
		role string
		ids  []string
	}{{"jump", r.Prefix}, {"target", r.Targets}} {
		for i, id := range group.ids {
			if _, err := tx.ExecContext(ctx, "INSERT INTO remote_route_members VALUES(?,?,?,?)", r.ID, id, group.role, i); err != nil {
				return err
			}
		}
	}
	return writeRemoteAudit(ctx, tx, remote.AuditEntry{Action: event.ActionRemoteSaveRoute, Resource: r.ID, Actors: []remote.Principal{port.AdminAuditActor(ctx)}, Outcome: "ok"})
}

// DeleteRoute 核对原修订后移除路线及其绑定。
func (d *Database) DeleteRoute(ctx context.Context, id, revision string) error {
	return d.changeResource(ctx, event.ActionRemoteDeleteRoute, id, nil, "DELETE FROM remote_routes WHERE id=? AND revision=?", id, revision)
}

// SaveHostConnection 在同一事务内保存地址、该目标的路线和操作记录。
func (d *Database) SaveHostConnection(ctx context.Context, h remote.Host, previous string, jumps []string, revision string) error {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	action := event.ActionRemoteCreateHost
	if previous == "" {
		_, err = tx.ExecContext(ctx, "INSERT INTO remote_hosts(id,address) VALUES(?,?)", h.ID, h.Address)
	} else {
		action = event.ActionRemoteUpdateHost
		var result sql.Result
		result, err = tx.ExecContext(ctx, "UPDATE remote_hosts SET address=? WHERE id=? AND address=?", h.Address, h.ID, previous)
		if err == nil {
			var n int64
			n, err = result.RowsAffected()
			if err == nil && n != 1 {
				return port.ErrDenied
			}
		}
	}
	if err != nil {
		return err
	}
	var routeID string
	err = tx.QueryRowContext(ctx, "SELECT route_id FROM remote_route_members WHERE host_id=? AND role='target'", h.ID).Scan(&routeID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	var old remote.Route
	if routeID != "" {
		rows, err := storedRoutes(ctx, tx, routeID)
		if err != nil {
			return err
		}
		if len(rows) != 1 {
			return port.ErrDenied
		}
		old = rows[0]
	}
	if old.Revision != revision {
		return port.ErrDenied
	}
	if !slices.Equal(old.Prefix, jumps) || (routeID != "" && len(jumps) == 0) {
		next := remote.Route{ID: "host-" + rand.Text(), Revision: rand.Text(), Prefix: jumps, Targets: []string{h.ID}, MaxJumps: len(jumps)}
		expected := ""
		if routeID != "" {
			if len(old.Targets) > 1 {
				old.Targets = slices.DeleteFunc(old.Targets, func(id string) bool { return id == h.ID })
				old.Revision = rand.Text()
				if err := saveRouteTx(ctx, tx, old, revision); err != nil {
					return err
				}
			} else if len(jumps) == 0 {
				if _, err := tx.ExecContext(ctx, "DELETE FROM remote_routes WHERE id=?", routeID); err != nil {
					return err
				}
			} else {
				next.ID = routeID
				expected = revision
			}
		}
		if len(jumps) > 0 {
			if err := saveRouteTx(ctx, tx, next, expected); err != nil {
				return err
			}
		}
	}
	if err := writeRemoteAudit(ctx, tx, remote.AuditEntry{Action: action, Resource: h.ID, Actors: []remote.Principal{port.AdminAuditActor(ctx)}, Outcome: "ok"}); err != nil {
		return err
	}
	return tx.Commit()
}
