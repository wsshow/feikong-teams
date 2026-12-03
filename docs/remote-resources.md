# 远程资源目录

应用目录的本地管理员可以用 CLI 登记主机、工作空间和读取授权。目录由该应用实例的 SQLite 保存。管理命令会取得应用目录锁，运行中的 Web 或服务实例已持锁时请使用该实例支持的接口。

```sh
fkteams remote host-add build build.example.org:22
fkteams remote workspace-add docs build /srv/docs
fkteams remote grant-read docs user alice
fkteams remote workspace-list
fkteams remote revoke-read docs user alice
```

命令使用稳定 ID。IPv6 端点使用方括号和端口。工作空间根使用规范的远端绝对路径。删除工作空间会同时删除所有授权；重新登记同名工作空间需要重新授权。删除主机前须先移除其工作空间。主体类型支持 user、agent 和 client；读取授权按调用链取交集。

侧栏“远程资源”（/remote）展示当前账号的工作空间、主机和根目录，可刷新授权列表。Web 与 API 模式通过 `GET /api/fkteams/remote/workspaces` 查询当前登录用户获准读取的工作空间。使用现有登录 Cookie 或 Bearer 凭据，响应中每项包括 id、host_id 和 root。未授权任何工作空间时返回空列表。Web 登录关闭时此接口返回 HTTP 401。当前 Web 登录使用配置中的单个用户。

目录操作本身不拨号，不导入旧 Agent SSH 配置。已有 ssh 工具继续使用原有配置，目录授权只作用于接入新目录的入口。

## 通过 SFTP 下载已知路径的文件

管理员从独立可信渠道核对目标 SSH 服务器的 SHA-256 主机密钥指纹，并选定应用进程的本机 SSH Agent 中用于登录的公钥指纹。两者均为公开指纹，SQLite 只保存指纹和登录用户名。运行服务的环境需要可访问的 Unix SSH Agent 套接字（SSH_AUTH_SOCK）。容器部署时应为服务提供专用身份；此方式尚未适配 Windows 原生 Agent 命名管道。

```sh
fkteams remote read-profile build reader "$HOST_KEY_FINGERPRINT" "$IDENTITY_FINGERPRINT"
```

在“远程资源”页面选择工作空间，输入相对路径后下载。已获授权的 Web 用户也可通过 `GET /api/fkteams/remote/workspaces/docs/file?path=reports%2Fsummary.txt` 读取工作空间内的文件。响应为附件。每次读取单独验证主机密钥和用户授权，最长 30 秒，每文件最多 1 MiB。远端需要 SFTP 子系统和对文件的读取权限。使用服务器端受限的只读账号隔离工作空间，尤其是其他进程可同时修改目录树的场景。客户端拒绝路径穿越、非规范根、符号链接及特殊文件；服务端隔离承担并发替换路径时的访问边界。

## 查询操作审计

本地管理员使用 `fkteams remote audit 0` 获取最新的 100 条记录。传入本页最后一条的 sequence 获取更早的记录。主机、工作空间、身份绑定和授权变更与审计记录在同一事务中提交。文件读取记录主体链、工作空间、结果和时间，省略文件名、文件内容和签名材料；持久化审计失败时不交付文件。本机管理命令记录为应用目录管理员，通过 HTTP 修改授权记录实际登录的主体。

## 运行中授权与撤权

本机管理员可在启动服务前执行 `fkteams remote manager-add alice` 授予指定 Web 用户管理工作空间读取授权的权限。登录后调用 `PUT /api/fkteams/remote/workspaces/docs/read-grants`，请求体示例为 `{"subject":{"kind":"user","id":"alice"},"allow":false}`。allow 为 true 时授予权限，为 false 时撤销。管理权限和文件读取权限分别检查。已认证但未获管理权限的用户收到 HTTP 403。变更与操作人审计同时提交，撤权也会中止相关的在途文件读取。使用 `manager-remove` 可移除该用户的管理权限。
