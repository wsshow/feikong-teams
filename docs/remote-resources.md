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
