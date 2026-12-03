# 远程资源目录

在 Web 的 **远程资源 → 实例管理** 中可以维护主机、读取身份、工作空间、读取授权、授权管理员、只读凭据和审计。先在 **配置 → 服务 → Web 认证** 中启用登录，再登录并选择服务端应用目录中的 `data/remote-owner.key`。服务每次启动时自动轮换该文件。远程部署需通过私有渠道取得此文件，并通过 HTTPS 访问页面。锁定管理或离开页面会清除页面持有的管理凭据。

首次使用时先添加主机，在主机详情绑定只读身份，再添加工作空间并授予读取权限。签发的只读凭据仅在页面显示一次。审计可按页查看更早的记录。

本地管理员也可以用 CLI 管理同一份 SQLite 目录。管理命令会取得应用目录锁，运行中的 Web 或服务实例已持锁时请使用该实例支持的接口。

```sh
fkteams remote host-add build build.example.org:22
fkteams remote workspace-add docs build /srv/docs
fkteams remote grant-read docs user alice
fkteams remote workspace-list
fkteams remote revoke-read docs user alice
```

命令使用稳定 ID。IPv6 端点使用方括号和端口。工作空间根使用规范的远端绝对路径。删除工作空间会同时删除所有授权；重新登记同名工作空间需要重新授权。删除主机前须先移除其工作空间。主体类型支持 user、agent 和 client；读取授权按调用链取交集。

侧栏“远程资源”（/remote）展示当前账号的工作空间、主机和根目录，可刷新授权列表。Web 与 API 模式通过 `GET /api/fkteams/remote/workspaces` 查询当前登录用户获准读取的工作空间。使用现有登录 Cookie 或 Bearer 凭据，响应中每项包括 id、host_id 和 root。未授权任何工作空间时返回空列表。未提供专用只读凭据且 Web 登录关闭时，此接口返回 HTTP 401。当前 Web 登录使用配置中的单个用户。

目录操作本身不拨号，不导入旧 Agent SSH 配置。自定义角色的旧 ssh 工具继续使用原有配置。内置 @remote 使用下文的只读工作空间工具。

## 通过 SFTP 下载已知路径的文件

管理员从独立可信渠道核对目标 SSH 服务器的 SHA-256 主机密钥指纹，并选定应用进程的本机 SSH Agent 中用于登录的公钥指纹。两者均为公开指纹，SQLite 只保存指纹和登录用户名。运行服务的环境需要可访问的 Unix SSH Agent 套接字（SSH_AUTH_SOCK）。容器部署时应为服务提供专用身份；此方式尚未适配 Windows 原生 Agent 命名管道。

```sh
fkteams remote read-profile build reader "$HOST_KEY_FINGERPRINT" "$IDENTITY_FINGERPRINT"
```

在“远程资源”页面选择工作空间，输入相对路径后下载。已获授权的 Web 用户也可通过 `GET /api/fkteams/remote/workspaces/docs/file?path=reports%2Fsummary.txt` 读取工作空间内的文件。响应为附件。每次读取单独验证主机密钥和用户授权，最长 30 秒，每文件最多 1 MiB。远端需要 SFTP 子系统和对文件的读取权限。使用服务器端受限的只读账号隔离工作空间，尤其是其他进程可同时修改目录树的场景。客户端拒绝路径穿越、非规范根、符号链接及特殊文件；服务端隔离承担并发替换路径时的访问边界。

## 受管 SSH Agent 凭证

在 **远程资源 → 实例管理 → SSH 凭证** 登记一个稳定 ID 和 SSH Agent 公钥的 SHA-256 指纹。在主机详情的“签名身份”中选中该 ID，再保存读取身份。每台主机仍需分别填写登录用户和经独立核对的主机指纹。SSH Agent 持有私钥，目录只保存公开指纹、版本和撤销状态。

凭证详情列出绑定主机。“检查 Agent 加载状态”只比对已登记的公钥或用户证书指纹，显示服务端 SSH Agent 当前是否持有对应身份。证书配置使用证书自身的指纹，远端仍须信任签发 CA 及登录主体。此检查不会测试目标服务器登录。

轮换时先将新身份加入服务进程使用的 SSH Agent，并在目标账号部署相应公钥。随后在页面提交新指纹，当前版本匹配才生效。一次轮换更新所有显式绑定的读取，并中止使用该引用的在途读取。撤销永久停用此 ID，重新绑定需要选取其他有效身份。直接填写指纹的旧配置保持独立；只有改为引用后才参与该引用的轮换与撤销。

本机 CLI 的对应入口是 `credential-add`、`credential-list`、`credential-status`、`read-profile-ref`、`credential-rotate` 和 `credential-revoke`。轮换和撤销使用列表中的版本号。凭证变更和审计在同一事务中提交。

## 多跳候选路线检查

在 **远程资源 → 实例管理 → 路线检查** 中按顺序选择跳板和目标，提交本次允许的中间跳板数。CLI 的同一入口是 `fkteams remote route-review 2 jump-a,jump-b,target`。检查使用同一个数据库快照，逐项报告缺失的节点、重复节点或相同登记端点、主机指纹缺失、身份缺失或凭证已撤销。目标不计入中间跳板数。端点比较支持大小写、域名尾点和 IP 地址规范化。

单击 **检查路线配置** 可以预检目录。单击 **实连验证** 会通过各节点已登记的主机指纹和登录身份逐跳建立 SSH 连接。选取第二个目标后，两个目标共用本次请求已认证的跳板。页面分别显示各跳板和目标的结果，返回前再次检查连接；上游断开会使已经通过的下游结果失效。目标连接随验证结束释放。勾选 **复用本次管理会话的跳板连接** 后，同一页面上的后续验证可沿用相同前缀，页面会标出复用的跳板。每次验证仍检查当前目录、凭证版本及解锁文件。取消勾选或锁定管理可释放本页租约，空闲跳板在 30 秒后回收。

在 **保存路线与目标绑定** 中填写路线 ID，可将当前跳板顺序、跳数上限与目标保存到实例目录。一个目标绑定一条已保存路线，一条路线可以绑定多个目标。载入路线后可从绑定目标中选择一至两台验证。编辑、删除和实连均核对当前修订号；其他管理员更改路线时，旧表单需要重新载入，正在使用旧版本的验证会中止。

## 加密托管手动实连凭证

在 **远程资源 → 实例管理 → 加密托管** 生成并下载解锁文件，单独备份，再选择该文件。选择已登记的主机，填写登录名及独立核对的 SSH 主机公钥 SHA-256 指纹，录入密码或上传私钥；加密私钥还需填写其口令。在服务器控制台可用 `ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub -E sha256` 核对 Ed25519 主机指纹。若服务器提供多种主机公钥，可在表单中指定与核对结果对应的算法。页面通过 HTTPS 或本机回环接收这些输入。反向代理终止 TLS 时须配置可信代理并传递经代理校验的协议头。

SQLite 保存 AES-256-GCM 密文、公开的主机绑定及修订号。实例中的托管凭证共用同一个随机解锁文件，密钥由管理员保管。锁定管理、刷新页面或重启服务后，使用托管凭证须重新选择文件。丢失解锁文件时，移除全部托管凭证再重新登记。轮换或移除会中断正在使用该主机的实连验证。管理员可在 **路线检查** 中直接加载解锁文件并验证。

每台主机可单独配置手动实连凭证。存在托管凭证时实连优先使用该配置；移除后可使用已经登记的 SSH Agent 身份。工作空间文件读取使用独立的读取授权和签名身份。Web 登录用户下载绑定到路线的工作空间文件时，每一跳都需要配置读取身份，文件内容只从目标上的已发布目录读取。独立 API 凭据的文件读取限于直连工作空间。在 Web 对话中，直接选中的 Agent 读取已绑定跳板的文件时，发起者会看到路线、工作空间和文件名。每次确认只授权本次读取；等待期间改变授权或路线会取消读取。

## 查询操作审计

本地管理员使用 `fkteams remote audit 0` 获取最新的 100 条记录。传入本页最后一条的 sequence 获取更早的记录。主机、工作空间、身份绑定和授权变更与审计记录在同一事务中提交。文件读取记录主体链、工作空间、结果和时间，省略文件名、文件内容和签名材料；持久化审计失败时不交付文件。本机管理命令记录为应用目录管理员，通过 HTTP 修改授权记录实际登录的主体。

## 运行中授权与撤权

本机管理员可在启动服务前执行 `fkteams remote manager-add alice` 授予指定 Web 用户管理工作空间读取授权的权限。已授予管理权的用户可在“远程资源”页面的“读取授权”区域选择工作空间，查看当前主体列表，并授予或撤销读取权限。也可登录后调用 `PUT /api/fkteams/remote/workspaces/docs/read-grants`，请求体示例为 `{"subject":{"kind":"user","id":"alice"},"allow":false}`。allow 为 true 时授予权限，为 false 时撤销。管理权限和文件读取权限分别检查。已认证但未获管理权限的用户收到 HTTP 403。变更与操作人审计同时提交，撤权也会中止相关的在途文件读取。使用 `manager-remove` 可移除该用户的管理权限。

## 在对话中读取文件

在智能体配置中启用“远程运维”。将同一工作空间的读取权限分别授予当前登录用户和 agent 类型的 remote 主体。在 Web 对话中直接选中该智能体，指定工作空间 ID 和文件相对路径。remote_workspaces 返回两份授权的交集，remote_read 返回至多 16 KiB 的 UTF-8 文本并标记截断。工具调用不接受自报用户或 Agent 身份。

此入口支持已登录 Web 用户明确选择的直接智能体请求（HTTP、SSE、WebSocket）。Runner 可以复用，用户身份每次执行时绑定。自动委派、调度、消息通道和未提供该身份的 CLI 调用会拒绝读取。新生成的配置示例使用 remote 工具组，不含 SSH 密码字段。若需沿用旧工具，请核对自定义角色的 ssh 配置及其独立权限范围。

## 给用户或客户端签发独立只读凭据

本机管理员可用 `fkteams remote issue-read-key laptop user alice 24h` 签发限时只读凭据，并将输出安全交付给该用户。client 类型可用于独立的 API 客户端。数据库只保存随机凭据的 SHA-256 摘要、身份和到期时间。签发凭据后仍需对相应主体执行 grant-read。凭据可通过 `fkteams remote revoke-read-key laptop` 注销。

通过 HTTPS 的 Authorization Bearer 请求头使用凭据，只能访问远程工作空间列表和单文件下载两个 GET 接口。每个用户按各自授权获取结果。这类凭据不能访问通用应用设置、对话和授权管理接口。它独立于 Web 管理员登录，不会为浏览器建立应用登录会话。对外部署时仍需启用现有 Web 登录以保护应用的其他入口。

## 实施与验收范围

| 场景 | 当前结果 | 验证依据 |
| --- | --- | --- |
| 主机、工作空间、读取权限、审计 | Web 实例管理与 CLI 均可管理，授权管理员可单独维护读取授权 | SQLite 升级、回滚、重启、删除重建、Web 管理生命周期、管理权与读权分离测试 |
| 两个用户访问不同工作空间 | 通过独立只读凭据验证 HTTP 列表隔离，单独注销一个凭据后另一个仍有效。Web 应用交互登录沿用现有实例账号 | [路由测试](../internal/adapters/transport/http/router/remote_test.go) |
| Web 下载与直接选中的 Agent 读取 | Web 交互下载覆盖直连和三跳受限 SFTP。直接选中的 Agent 取用户与 Agent 授权的交集，读取多跳工作空间还要由当前用户逐文件确认。两者均校验主机指纹、路径和读取上限 | [本地真实 SSH/SFTP 协议及工具调用测试](../internal/adapters/tools/builtin/ssh/workspace_reader_test.go)、[撤权和持久化测试](../internal/adapters/storage/sqlite/remote_test.go) |
| 在途操作及应用关闭 | 已验证撤权后丢弃返回数据，以及 HTTP 停止时取消并排空读取和审计 | [HTTP 测试](../internal/adapters/transport/http/handler/remote_test.go) |
| 平台覆盖 | 远程读取相关 Go 包已对 Linux、macOS、Windows 的 AMD64 与 ARM64 交叉编译。真实协议测试运行在开发机上的临时 SSH/SFTP 服务 | 尚无六平台真实登录验收、第三方 SSH 服务兼容矩阵或吞吐数据 |
| SSH Agent 凭证引用 | 已实现 Web 与 CLI 登记、绑定、轮换和撤销，保留 v6 直连配置 | 真实 SSH/SFTP 认证、共享身份在途读取、过期版本、重启与迁移测试 |
| 管理员手动实连 | 两台跳板、两个目标分别完成认证，跳板各接受一次连接。断开第二台跳板时已连接目标失效；替换跳板指纹会阻止后续登录 | [隔离 SSH 服务实测](../internal/adapters/tools/builtin/ssh/manual_probe_test.go) |
| 密码与私钥托管 | Web 创建、轮换、移除，私钥口令校验，错误解锁文件在拨号前拒绝，存储重启后可重新解锁 | [真实 HTTP 与 SSH 验证](../internal/adapters/tools/builtin/ssh/manual_web_test.go)、[私钥及存储重启](../internal/adapters/tools/builtin/ssh/manual_probe_test.go) |
| 跨请求跳板复用 | 管理会话隔离、并发建连合并、凭证轮换、上游失效、最后一个租约释放后的回收及服务关闭 | [租约测试](../internal/adapters/tools/builtin/ssh/probe_prefix_test.go)、[Web 实连测试](../internal/adapters/tools/builtin/ssh/manual_web_test.go) |
| 后续阶段 | 持久远程执行、可恢复传输、同步、PTY、管理型运维、隧道与外部 MCP Server 尚未交付 | 见[完整目标架构](remote-infrastructure-design.md) |
