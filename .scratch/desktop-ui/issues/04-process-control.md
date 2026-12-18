# 04: 进程级启停（Windows SCM / Linux systemctl）

**What to build:** 面板提供启动 / 停止守护进程服务的动作。Windows 复用 `windows/svc/mgr`（已在依赖中，`service_windows.go` 已有 Stop/Query/Delete 模式）；Linux 通过 `systemctl start/stop ftpup`。无权限时面板按钮**置灰并显示明确原因**，绝不静默失败；进程级动作与功能级动作在 UI 上清晰区分。

**Blocked by:** 01（只读 Web 面板）

**Status:** implemented（真机权限冒烟待人工）

- [x] Windows：通过 `windows/svc/mgr` 实现服务的启动 / 停止 / 状态查询（不新增 System 以外依赖）
- [x] Linux：通过 `systemctl` 包装实现启动 / 停止 / 状态查询（系统实例 `ftpup.service`）
- [x] 面板展示服务当前状态（running / stopped / unknown），与功能级控制状态区分
- [x] 无权限（Windows 非管理员、Linux 无 polkit/root）时按钮置灰并给出明确原因与提权提示，不后台静默失败
- [x] UI 明确区分"停止服务"（进程级）与"暂停上传"（功能级）
- [x] 平台分文件实现，非支持平台给出清晰错误
- [ ] 手工冒烟：Windows 以管理员在有 / 无权限两种情形下各验证一次；Linux 同 polkit 有 / 无 — 待人工验证
- [x] 三平台 `CGO_ENABLED=0` 构建通过（红线：无 cgo 依赖）

## Comments

- 2026-12-19 实现提交 `012ee2a`。新增 `internal/service/controller.go`（`Controller` 接口 + `State`）+ 平台分文件（windows/linux/other）；无新增依赖（复用既有 `x/sys`）。
- 面板新增 `GET/POST /api/service`；UI 分「功能级 / 进程级」两区。
- 待人工冒烟：Windows 管理员有/无权限、Linux polkit 有/无；Linux `linuxControllable()` 的 polkit 探测为启发式（root 或存在 `DISPLAY`/`WAYLAND_DISPLAY`），冒烟时确认。
