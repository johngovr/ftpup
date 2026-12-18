# 01: 只读 Web 面板（历史 / 统计 / 通知）

**What to build:** 桌面代理（`ftpup agent`，删除 `notify`）在 `127.0.0.1` 随机端口内起一个 HTTP 服务，用 `go:embed` 打包静态页面，提供上传历史、每日统计与近期通知的**只读**面板；数据复用 `internal/state`（`OpenReadOnly` + `QueryHistory` + `AggregateStats` + `notification` 表），daemon 与 schema 零改动。面板仅绑定回环、要求随机 token，`ftpup panel` 在默认浏览器打开面板（代理未运行则先拉起）。

**Blocked by:** None（can start immediately）

**Status:** ready-for-agent

- [ ] 新增 `internal/web` 包：`go:embed` 静态资源 + `/api/history`、`/api/stats`、`/api/notifications`、`/api/status` 只读 JSON 端点
- [ ] 历史端点复用 `state.HistoryFilter`（文件名模糊、状态、时间范围、limit），分页可用
- [ ] 统计端点复用 `state.AggregateStats`，传输量口径与 `ftpup stats` 一致（只计 `ok` + `overwritten`）
- [ ] 通知端点展示最近 `notification` 事件（标题 / 正文 / 时间 / 严重级别）
- [ ] 新增 `ftpup agent` 子命令（通知 + 面板），**删除 `notify` 命令入口**，`internal/notify` 退为「事件 + Displayer」
- [ ] `ftpup panel [-config]` 在默认浏览器打开面板（Windows 系统默认浏览器；Linux `xdg-open`）；代理未运行时先拉起（复用单实例锁）
- [ ] HTTP 仅绑定 `127.0.0.1`；每次启动生成随机 token；API 要求 `X-FTPUP-Token`；校验 `Host` 与 `Origin`
- [ ] 只读打开数据库，不建表、不迁移、不写库；WAL 缺 `-shm` 时沿用现有回退
- [ ] 实际监听信息写入运行时文件（Linux `$XDG_RUNTIME_DIR/ftpup-agent.json`，Windows 每用户目录，`0600`，含 `port/token/pid/version`），供 `panel` 与托盘读取；用 pid 处理陈旧文件
- [ ] daemon 与 schema **零改动**；面板与代理失败只记日志，不影响上传 / 删除 / 批次
- [ ] macOS 等不支持平台 `agent` 退出码 2
- [ ] `go test ./...`、`go vet ./...`、三平台 `CGO_ENABLED=0 make dist` 全绿（红线：无 cgo 依赖）
