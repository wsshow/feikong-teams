package commands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"fkteams/internal/app/execution"
	appremote "fkteams/internal/app/remote"
	"fkteams/internal/domain/remote"
	ucli "github.com/urfave/cli/v3"
)

func remoteCommand(opts Options) *ucli.Command {
	sub := func(name, usage, argsUsage string, count int, run func(context.Context, *appremote.Catalog, []string) (any, error)) *ucli.Command {
		return &ucli.Command{Name: name, Usage: usage, ArgsUsage: argsUsage, Action: func(ctx context.Context, cmd *ucli.Command) (err error) {
			args := cmd.Args().Slice()
			if len(args) != count {
				return fmt.Errorf("expected arguments: %s", argsUsage)
			}
			if opts.PrepareStorage != nil {
				ctx, err = opts.PrepareStorage(ctx)
				if err != nil {
					return err
				}
				if opts.CloseStorage != nil {
					defer func() { err = errors.Join(err, opts.CloseStorage()) }()
				}
			}
			catalog := execution.FromContext(ctx).RemoteCatalog
			if catalog == nil {
				return errors.New("remote catalog unavailable")
			}
			result, err := run(ctx, catalog, args)
			if err != nil {
				return err
			}
			if result != nil {
				return json.NewEncoder(cmd.Root().Writer).Encode(result)
			}
			return nil
		}}
	}
	access := func(allow bool) func(context.Context, *appremote.Catalog, []string) (any, error) {
		return func(ctx context.Context, c *appremote.Catalog, a []string) (any, error) {
			return nil, c.SetReadGrant(ctx, a[0], remote.Principal{Kind: a[1], ID: a[2]}, allow)
		}
	}
	return &ucli.Command{Name: "remote", Usage: "管理远程资源目录与读取授权", Commands: []*ucli.Command{
		sub("route-review", "静态检查有序路线，末项为目标主机", "MAX_JUMPS ORDERED_HOST_IDS_CSV", 2, func(ctx context.Context, c *appremote.Catalog, a []string) (any, error) {
			limit, err := strconv.Atoi(a[0])
			if err != nil {
				return nil, err
			}
			return c.ReviewRoute(ctx, strings.Split(a[1], ","), limit)
		}),
		sub("host-add", "登记主机", "HOST_ID HOST:PORT", 2, func(ctx context.Context, c *appremote.Catalog, a []string) (any, error) {
			return nil, c.CreateHost(ctx, remote.Host{ID: a[0], Address: a[1]})
		}),
		sub("read-profile", "绑定主机与 SSH Agent 公钥指纹", "HOST_ID USER HOST_FINGERPRINT IDENTITY_FINGERPRINT", 4, func(ctx context.Context, c *appremote.Catalog, a []string) (any, error) {
			return nil, c.SetReadProfile(ctx, a[0], remote.ReadProfile{Username: a[1], HostKey: a[2], Identity: a[3]})
		}),
		sub("credential-add", "登记 SSH Agent 凭证引用", "CREDENTIAL_ID FINGERPRINT", 2, func(ctx context.Context, c *appremote.Catalog, a []string) (any, error) {
			return nil, c.CreateAgentCredential(ctx, a[0], a[1])
		}),
		sub("credential-status", "检查已登记指纹是否加载在服务端 SSH Agent 中", "CREDENTIAL_ID", 1, func(ctx context.Context, c *appremote.Catalog, a []string) (any, error) {
			return c.InspectAgentCredential(ctx, a[0])
		}),
		sub("credential-list", "查看 SSH Agent 凭证及版本", "", 0, func(ctx context.Context, c *appremote.Catalog, _ []string) (any, error) {
			inventory, err := c.OwnerInventory(ctx)
			return inventory.Credentials, err
		}),
		sub("credential-rotate", "轮换指定版本的凭证", "CREDENTIAL_ID VERSION FINGERPRINT", 3, func(ctx context.Context, c *appremote.Catalog, a []string) (any, error) {
			v, err := strconv.ParseInt(a[1], 10, 64)
			if err != nil {
				return nil, err
			}
			return nil, c.RotateAgentCredential(ctx, a[0], a[2], v)
		}),
		sub("credential-revoke", "永久撤销指定版本的凭证", "CREDENTIAL_ID VERSION", 2, func(ctx context.Context, c *appremote.Catalog, a []string) (any, error) {
			v, err := strconv.ParseInt(a[1], 10, 64)
			if err != nil {
				return nil, err
			}
			return nil, c.RevokeAgentCredential(ctx, a[0], v)
		}),
		sub("read-profile-ref", "绑定主机信任与受管凭证", "HOST_ID USER HOST_FINGERPRINT CREDENTIAL_ID", 4, func(ctx context.Context, c *appremote.Catalog, a []string) (any, error) {
			return nil, c.SetReadProfile(ctx, a[0], remote.ReadProfile{Username: a[1], HostKey: a[2], CredentialID: a[3]})
		}),
		sub("host-list", "查看主机", "", 0, func(ctx context.Context, c *appremote.Catalog, _ []string) (any, error) { return c.Hosts(ctx) }),
		sub("host-remove", "移除未使用的主机", "HOST_ID", 1, func(ctx context.Context, c *appremote.Catalog, a []string) (any, error) {
			return nil, c.DeleteHost(ctx, a[0])
		}),
		sub("workspace-add", "登记远程工作空间", "WORKSPACE_ID HOST_ID ROOT", 3, func(ctx context.Context, c *appremote.Catalog, a []string) (any, error) {
			return nil, c.CreateWorkspace(ctx, remote.Workspace{ID: a[0], HostID: a[1], Root: a[2]})
		}),
		sub("workspace-list", "查看工作空间", "", 0, func(ctx context.Context, c *appremote.Catalog, _ []string) (any, error) { return c.Inventory(ctx) }),
		sub("workspace-remove", "移除工作空间及其授权", "WORKSPACE_ID", 1, func(ctx context.Context, c *appremote.Catalog, a []string) (any, error) {
			return nil, c.DeleteWorkspace(ctx, a[0])
		}),
		sub("issue-read-key", "签发仅可读取授权工作空间的限时凭据", "KEY_ID user|client SUBJECT TTL", 4, func(ctx context.Context, c *appremote.Catalog, a []string) (any, error) {
			ttl, err := time.ParseDuration(a[3])
			if err != nil {
				return nil, err
			}
			token, err := c.IssueReadKey(ctx, a[0], remote.Principal{Kind: a[1], ID: a[2]}, ttl)
			if err != nil {
				return nil, err
			}
			return struct {
				Token string `json:"token"`
			}{token}, nil
		}),
		sub("revoke-read-key", "撤销指定只读凭据", "KEY_ID", 1, func(ctx context.Context, c *appremote.Catalog, a []string) (any, error) {
			return nil, c.RevokeReadKey(ctx, a[0])
		}),
		sub("manager-add", "允许某个 Web 用户管理远程工作空间读取授权", "USERNAME", 1, func(ctx context.Context, c *appremote.Catalog, a []string) (any, error) {
			return nil, c.SetManager(ctx, a[0], true)
		}),
		sub("manager-remove", "撤销 Web 用户的授权管理权限", "USERNAME", 1, func(ctx context.Context, c *appremote.Catalog, a []string) (any, error) {
			return nil, c.SetManager(ctx, a[0], false)
		}),
		sub("audit", "分页查询操作审计，0 表示最新一页", "BEFORE_SEQUENCE", 1, func(ctx context.Context, c *appremote.Catalog, args []string) (any, error) {
			before, err := strconv.ParseInt(args[0], 10, 64)
			if err != nil {
				return nil, err
			}
			return c.AuditBefore(ctx, before)
		}),
		sub("grant-read", "授予读取权限", "WORKSPACE_ID user|agent|client SUBJECT", 3, access(true)),
		sub("revoke-read", "撤销读取权限", "WORKSPACE_ID user|agent|client SUBJECT", 3, access(false)),
	}}
}
