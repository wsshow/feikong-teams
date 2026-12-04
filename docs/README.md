# fkteams 文档中心

首次使用请从[安装、登录和启动 Web 界面](../README.md#快速开始)开始。

## 入门

| 文档 | 内容 |
| --- | --- |
| [使用指南](./usage.md) | 运行模式、模型登录、CLI 命令、工作区约定和定时任务 |
| [配置指南](./configuration.md) | 配置文件、模型、智能体、工具、环境变量和数据目录 |
| [部署指南](./deployment.md) | 发行版安装、源码构建、前端开发和 Docker 部署 |

## 协作与扩展

| 文档 | 内容 |
| --- | --- |
| [自定义智能体](./custom-agents.md) | 创建和配置专属智能体 |
| [圆桌会议模式](./roundtable.md) | 多智能体讨论的使用和配置 |
| [Skills 指南](./skills.md) | 安装、创建和管理技能 |
| [MCP 工具集成](./mcp.md) | 接入 MCP 服务和外部工具 |
| [JavaScript 扩展](./javascript.md) | 在 Web 中创建工具和流程 Hooks |
| [聊天通道](./channels.md) | 配置 Discord、QQ 和微信通道 |

## 核心能力

| 文档 | 内容 |
| --- | --- |
| [个人助手](./personal-assistant.md) | 常驻会话、任务跟进与后台结果通知 |
| [助手交互界面](./assistant-ui.md) | 表单、图表和输入框命令 |
| [远程资源](./remote-resources.md) | 连接 SSH 服务器、传输文件、使用交互终端和查看操作记录 |
| [长期记忆](./memory.md) | 助手主动读写、存储和检索机制 |
| [多模态支持](./multimodal.md) | 图片、音频、视频和文件输入 |

## API 与集成

- [HTTP、WebSocket 与 SSE 接口](./api/README.md#接口导航)涵盖聊天、会话、流式任务、文件与配置管理。
- [OpenAI 兼容接口](./api/openai.md)提供模型列表与 Chat Completions 代理。
- [fkteams CLI 技能](./skills/fkteams/SKILL.md)供其他智能体调用本机命令。

## 设计与安全

| 文档 | 内容 |
| --- | --- |
| [架构设计](./architecture.md) | 分层架构、核心接口和扩展边界 |
| [远程基础设施设计目标](./remote-infrastructure-design.md) | 远程工作空间、持久作业和同步的后续设计 |
| [事件协议](./events.md) | CLI、Web、API 和通道共用的事件约定 |
| [存储与升级](./storage.md) | 数据位置、首次升级、备份和恢复 |
| [Web 主题](./web-theme.md) | 前端配色、样式与会话间距约定 |
| [开发指南](../AGENTS.md) | 编码约定、常用命令和验证要求 |
| [安全说明](./security.md) | 工具权限、路径边界和部署安全建议 |

## 界面预览

### Web

![fkteams Web 主界面](./images/fkteams_web_main.png)

### 终端

![fkteams 终端 TUI](./images/fkteams_tui_main.png)
