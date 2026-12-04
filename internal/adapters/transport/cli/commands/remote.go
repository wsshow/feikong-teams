package commands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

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
	return &ucli.Command{Name: "remote", Usage: "管理远程 SSH 连接和凭据", Commands: []*ucli.Command{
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
		sub("audit", "分页查询操作审计，0 表示最新一页", "BEFORE_SEQUENCE", 1, func(ctx context.Context, c *appremote.Catalog, args []string) (any, error) {
			before, err := strconv.ParseInt(args[0], 10, 64)
			if err != nil {
				return nil, err
			}
			return c.AuditBefore(ctx, before)
		}),
	}}
}
