# 03: 功能级控制通道（daemon IPC + 面板控制）

**What to build:** daemon 新增本地控制通道（Linux unix socket `$XDG_RUNTIME_DIR/ftpup-agent.sock` `0600` / Windows 命名管道 `\\.\pipe\ftpup-control`，换行分隔 JSON），支持功能级控制 `pause` / `resume` / `retry-now` / `flush-now`；面板通过该通道发送控制指令并提供对应按钮。IPC 由操作系统按用户隔离，不加应用层 token。`[control].enabled = false` 时 daemon 不挂监听，面板按钮置灰并说明原因。

**Blocked by:** 01（只读 Web 面板）

**Status:** implemented（Windows 命名管道 SDDL 仅交叉编译验证，真机冒烟待人工）

- [x] 新增 `internal/control` 包：协议 + daemon 侧 server + 代理侧 client，按平台分文件
- [x] Linux unix socket 权限 `0600`；Windows 命名管道用安全描述符限定当前用户（接受纯 Go 依赖 `github.com/Microsoft/go-winio`）
- [x] 协议为换行分隔 JSON：请求 `{"cmd":"..."}`，响应 `{"ok":bool,"message":string,"data":{...}}`
- [x] daemon 侧 server 随 `ctx` 优雅关闭；`[control].enabled`（默认 true）门控
- [x] `internal/app` 暴露 `Pause` / `Resume` / `RetryNow` / `FlushNow`
- [x] `pause` 语义：仅停止接收新上传、放行在途任务（graceful）；不产生半截上传或孤儿临时文件
- [x] 面板新增控制按钮：暂停 / 恢复 / 立即重试 / 立即上报批次；显示最近一次指令结果
- [x] `retry-now` 触发一次立即扫描 / 重试，无需等待 `scan_interval_seconds`
- [x] `flush-now` 立即 flush 当前待上报批次（等价于提前触发 `idle_flush`），不丢数据
- [x] 控制失败 / 通道不可用只记日志与返回错误，不影响上传、删除与批次发送
- [x] `internal/control` 两端往返单测通过（断言四种指令语义）
- [x] 三平台 `CGO_ENABLED=0` 构建通过（红线：无 cgo 依赖）

## Comments

- 2026-12-19 实现提交 `f8be4ce`。新增直接依赖 `github.com/Microsoft/go-winio v0.6.4`（纯 Go，Windows build tag），`x/sys` 转直接依赖；无 cgo。
- `status` 指令本 ticket 仅返回占位 `{"paused":bool}`，完整实时快照留待 ticket 05。
- 待人工冒烟：Windows 命名管道 + SDDL/`GetTokenUser` 真机路径（本环境仅交叉编译与本地 socket 往返验证）。
- `internal/scanner` 新增 `ScanNow()`；`internal/app` 新增 `Paused()` 占位快照。
