# 使用指南

## 运行模式

| 入口 | 命令 | 用途 |
| --- | --- | --- |
| Web | `fkteams web` | 打开 <http://localhost:23456>，选择工作模式并输入任务 |
| 终端 | `fkteams` | 默认团队模式，`-m deep` 启动深度模式，`-m group` 启动圆桌讨论 |
| API | `fkteams serve` | 独立提供 HTTP、WebSocket 和 SSE。可用 `--host` 和 `--port` 指定监听地址与端口 |

Web 侧栏可搜索和管理会话。“助手”会恢复常驻会话，适合跟进长期任务。参见[个人助手](personal-assistant.md)和 [API 文档](api/README.md)。

Web 任务运行时，新消息默认排为续问，在当前回合结束后处理。需要纠正当前任务时，在队列中把消息改为转向，助手在下一次模型调用前接收。尚未处理的消息可以编辑、删除或排序。

## 模型登录与管理

运行 `fkteams login` 按向导配置模型，也可直接指定服务商，如 `fkteams login deepseek`。GitHub Copilot 需有效订阅，支持设备码登录和导入 VS Code 保存的凭据。

```bash
fkteams login copilot            # 使用设备码登录
fkteams login copilot --import   # 使用 VS Code 凭据
fkteams model ls                 # 查看本地模型配置
fkteams model lr --name main     # 查询该配置对应的上游模型
fkteams model sw --name main     # 切换默认对话模型
fkteams model rm --name old-model
fkteams logout openai
```

手动编辑 TOML、接入 OpenAI 兼容服务或为不同用途指定模型，见[配置指南](configuration.md)。

## 命令行用法

```bash
fkteams -q "整理工作区的文档"                       # 回答后退出
git diff | fkteams -q "审查这次改动"                # 把管道内容附在问题后
fkteams agent list                                 # 查看可用角色
fkteams agent -n coder                             # 与指定角色交互
fkteams agent -n coder -q "解释项目结构" --format json
fkteams session list                               # 查找会话 ID
fkteams -r "<session-id>" -q "继续上次的任务"
```

管道有内容时自动进入查询模式。会话默认保存，使用 `--temporary`（或 `--temp`）可临时提问。恢复会话时省略 `-q` 即可继续交互。自动审批选项 `--approve` 的类别见[配置指南](configuration.md#工具权限审批)。

运行 `fkteams --help` 查看全部命令，或用 `fkteams <子命令> --help` 查看参数。例如，`fkteams auth` 管理 Web 登录，`fkteams tool list` 查看工具，`fkteams skill` 管理技能，`fkteams remote` 管理 SSH 连接和凭据。

## 终端交互

进入终端后输入任务。运行中按 Enter 发送补充指令，助手在下一次模型调用前接收。按 Esc 暂停任务，未处理的指令会回填到输入框。

| 操作 | 在终端内输入 |
| --- | --- |
| 查看帮助或退出 | `help`、`quit` 或 `q` |
| 切换工作模式 | `switch_work_mode` |
| 选择智能体 | 输入 `@` 选择角色，或输入 `@coder 帮我解释这个项目` |
| 保存、查看、加载、清空历史 | `save_chat_history`、`list_chat_history`、`load_chat_history`、`clear_chat_history` |
| 导出 Markdown 或 HTML | `save_chat_history_to_markdown`、`save_chat_history_to_html` |
| 查看、取消、删除定时任务 | `list_schedule`、`cancel_schedule`、`delete_schedule` |
| 查看、删除、清空长期记忆 | `list_memory`、`delete_memory`、`clear_memory` |

输入 `list_agents` 查看当前可用的智能体。安装、配置或扩展问题可直接询问 `@fkteams_helper`。新增角色见[自定义智能体](custom-agents.md)。

## 工作区项目约定

在应用工作区放置 `AGENTS.md`（也支持 `Agents.md`），即可向智能体提供项目规范、构建命令等约定。默认位置为 `~/.fkteams/workspace/AGENTS.md`，可用 `FEIKONG_APP_DIR` 更改应用目录。规则支持 `@import`，每次模型调用前加载，不写入会话历史。

## 定时任务

在对话中说“5 分钟后检查构建结果”或“每个工作日早上 9 点整理新闻”，也可在 Web 定时任务页创建、改期或取消。调度需要应用保持运行。Web 会提示未读结果，执行报告保存在应用目录的 `scheduler/results/`。若应用在执行中退出，请核对实际结果后再安排。见[后台安排与结果](personal-assistant.md#后台安排与结果)和[定时任务 API](api/schedule.md)。
