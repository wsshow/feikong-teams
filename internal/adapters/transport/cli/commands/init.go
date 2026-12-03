package commands

import (
	"context"
	"strings"

	"fkteams/internal/adapters/environment"
	"fkteams/internal/app/config"

	ucli "github.com/urfave/cli/v3"
)

// initCommand 创建 init 子命令
func initCommand() *ucli.Command {
	return &ucli.Command{
		Name:  "init",
		Usage: "初始化运行环境（安装/升级 uv 等依赖）",
		Flags: []ucli.Flag{
			&ucli.StringFlag{
				Name:  "env",
				Usage: "指定要初始化的环境（逗号分隔，如 uv,bun），设置后跳过交互选择；可选: " + strings.Join(environment.Names(), ", "),
			},
			&ucli.BoolFlag{
				Name:  "all",
				Usage: "初始化全部环境（跳过交互选择）",
			},
			&ucli.BoolFlag{
				Name:  "mirror",
				Usage: "生成镜像源配置文件（如 uv 的 PyPI 镜像、bun 的 npm 镜像）",
			},
		},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			if err := config.Init(); err != nil {
				return err
			}
			mirror := cmd.Bool("mirror")
			if cmd.Bool("all") {
				environment.RunWith(nil, mirror)
				return nil
			}
			if envStr := cmd.String("env"); envStr != "" {
				environment.RunWith(strings.Split(envStr, ","), mirror)
				return nil
			}
			environment.Run(mirror)
			return nil
		},
	}
}
