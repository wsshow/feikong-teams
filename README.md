<div align="center">
  <h1>fkteams 非空小队</h1>
  <p>
    <a href="https://github.com/wsshow/feikong-teams/releases"><img src="https://img.shields.io/github/v/release/wsshow/feikong-teams" alt="Release"></a>
    <a href="./go.mod"><img src="https://img.shields.io/github/go-mod/go-version/wsshow/feikong-teams" alt="Go Version"></a>
    <a href="./LICENSE"><img src="https://img.shields.io/github/license/wsshow/feikong-teams" alt="License"></a>
  </p>
  <p>可在本地运行的多智能体助手。用它编写代码、查资料、分析数据，或通过 SSH 管理服务器。</p>
</div>

![fkteams Web 任务执行界面](./docs/images/fkteams_web_task.png)

## 快速开始

### 1. 安装

Linux / macOS：

```bash
curl -fsSL https://raw.githubusercontent.com/wsshow/feikong-teams/main/install.sh | bash
```

Windows PowerShell：

```powershell
powershell -c "irm https://raw.githubusercontent.com/wsshow/feikong-teams/main/install.ps1 | iex"
```

也可以从 [GitHub Releases](https://github.com/wsshow/feikong-teams/releases) 手动下载。自定义安装目录等说明见[部署指南](./docs/deployment.md#安装发行版)。

使用 Docker 时，按[部署指南](./docs/deployment.md#docker-部署)启动容器并挂载数据目录。

### 2. 配置模型

```bash
fkteams login
```

登录向导支持常见 OpenAI 兼容模型服务和 GitHub Copilot。更多登录方式及手动配置方法见[配置指南](./docs/configuration.md)和[使用指南](./docs/usage.md#模型登录与管理)。

### 3. 启动 Web 界面

```bash
fkteams web
```

打开 <http://localhost:23456>，即可创建第一个多智能体任务。

## 使用方式

| 入口 | 启动方式 | 适用场景 |
| --- | --- | --- |
| Web UI | `fkteams web` | 日常使用、长任务跟踪和可视化管理 |
| CLI / TUI | `fkteams` | 终端工作流、开发与运维 |
| API 服务 | `fkteams serve` | 应用集成和自动化调用 |
| 消息通道 | 配置后运行 `fkteams web` 或 `fkteams serve` | Discord、QQ、微信机器人 |

在 Web 中可以让团队分工、查看工具调用、在运行中补充指令。侧栏的[个人助手](./docs/personal-assistant.md)会记住偏好并跟进交办，也可以为任务设置执行时间。连接 SSH 服务器后，可浏览和传输文件，或在终端中与助手协作。见[远程 SSH 连接](./docs/remote-resources.md)。

CLI 查询与会话恢复见[使用指南](./docs/usage.md)。应用集成见 [API 文档](./docs/api/README.md)。内置的 `@fkteams_helper` 可以解答安装、配置和扩展问题。

## 从源码构建

源码构建需要 Go 和 Bun：

```bash
git clone https://github.com/wsshow/feikong-teams.git
cd feikong-teams
make native
```

构建产物位于 `release/`。跨平台构建、前端开发和 Docker 部署见[部署指南](./docs/deployment.md)。

## 文档

[文档中心](./docs/README.md)收录配置、消息通道、Skills、MCP、自定义工具与智能体，以及架构和安全说明。

## 许可证

本项目采用 [MIT License](./LICENSE)。

## 致谢

fkteams 基于 [CloudWeGo Eino](https://github.com/cloudwego/eino)、[goja](https://github.com/dop251/goja)、[Bubble Tea](https://github.com/charmbracelet/bubbletea)、[Pterm](https://github.com/pterm/pterm) 和 [MCP Go](https://github.com/mark3labs/mcp-go) 等优秀开源项目构建。
