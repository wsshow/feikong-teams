# 自定义智能体使用指南

自定义智能体在 `~/.fkteams/config/config.toml` 的 `[[agents.items]]` 中定义。保存配置后会注册到全局智能体目录，可用于：

- 在聊天中通过 `@智能体ID` 指定单个智能体。
- 通过 `fkteams agent -n <智能体ID>` 单独运行。
- 在团队模式中由协调者按需调度。

## 内置角色如何分工

个人助手适合日常交办和跨会话续办。团队模式由协调者对单次任务的分工、验收和最终答复负责，简单任务直接完成。两者都可使用已启用的专业成员，普通交办无需手选角色。

| 需要的交付物 | 成员 | 默认启用 |
| --- | --- | --- |
| 代码实现、审查发现、测试结果 | `coder` 代码工程师 | 是 |
| 对外部问题的答复、时效判断和可核查来源 | `researcher` 研究员 | 是 |
| 对应版本的 fkteams 用法、配置或排错步骤 | `fkteams_helper` 非空小助手 | 是 |
| 基于结构化数据计算的指标、比较或工作簿 | `analyst` 数据分析师 | 否 |
| 已连接主机或绑定终端上的运维结果 | `remote` 远程运维 | 否 |
| 根据指定文档整理的摘要、版本差异或交接清单 | `generalist` 资料整理员（原通用助手） | 否 |

例如，“对比这两份发布说明，列出需要交接的变化”适合资料整理员。“查清上游在哪个版本引入了这项变化”适合研究员。“计算升级前后的错误率”适合数据分析师。旧配置和会话仍可使用 `generalist`，启用后也支持原别名 `assistant` 和 `小助`。

定时任务由后台执行器独立完成。圆桌按配置顺序轮流发言。Deep 模式面向需要多步查证和综合的问题，按配置使用规划和委派能力。这些角色和流程由相应入口创建。

## 配置示例

以下示例假定[模型池](configuration.md#模型池)中已配置 `id = "main"`。

```toml
[[agents.items]]
id = "frontend"
name = "前端开发专家"
description = "专注于前端开发的智能体"
model_id = "main"
prompt = """你是一个专业的前端开发工程师。
你擅长 React、TypeScript、CSS 和前端工程化。
"""
tools = ["command", "file", "search"]
enabled = true
```

## 字段说明

| 参数 | 说明 |
| ---- | ---- |
| `id` | 稳定智能体 ID，用于 `@` 引用、命令参数和工具标识 |
| `name` | 展示名称 |
| `description` | 能力描述 |
| `prompt` | 系统提示词 |
| `model_id` | 引用 `[[models]].id` |
| `tools` | 工具列表，可包含内置工具组、`javascript` 和 `mcp-<server_id>` |
| `enabled` | 是否启用该智能体 |

`id` 是引用标识，应保持稳定；`name` 只是展示名称，可以按需要调整。

自定义角色的 `prompt` 可引用 `{workspace_dir}`、`{os_type}` 和 `{os_arch}`。创建角色时按 fkteams 本机环境展开一次，保存的配置仍保留原模板。远程主机的目录与系统信息应从对应连接取得。

## 运行方式

```bash
# 直接查询
fkteams agent -n frontend -q "帮我创建一个 React 项目"

# 交互模式
fkteams agent -n frontend
```

## 工具选择

常用内置工具：

| 名称 | 说明 |
| ---- | ---- |
| `file` | 文件读写 |
| `git` | Git 仓库操作 |
| `command` | 命令执行 |
| `search` | 网络搜索 |
| `fetch` | 网页抓取 |
| `ask` | 向用户提问 |
| `uv` | Python uv 脚本 |
| `bun` | JavaScript bun 脚本 |

MCP 工具通过 `mcp-<server_id>` 引用，例如 `id = "filesystem"` 的 MCP 服务对应 `mcp-filesystem`。

Web 配置页支持直接选择工具，不需要手动记忆全部工具名。
