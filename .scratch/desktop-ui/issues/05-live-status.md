# 05: 实时状态（在途上传 / 队列 / 连接）

**What to build:** 面板展示实时运行态：当前在途上传的文件、待上传队列深度、连接 / 重连状态。当前这些状态只存在于 daemon 内存（`internal/app`），未落库；本 issue 复用 M3 的控制通道 `status` 指令按需返回快照（不落库、不改 schema），面板定期轮询刷新。

**Blocked by:** 03（功能级控制通道）

**Status:** implemented

- [x] 控制通道新增 `status` 指令，按需返回在途上传 / 队列深度 / 连接快照（JSON，置于响应 `data`）
- [x] 面板新增"运行状态"区域，定期轮询（如 2s）刷新；daemon 未运行时显示"未运行"
- [x] 快照口径与 `upload_record` 不冲突：已落库结果仍来自 01 的历史端点
- [x] 不新增 state schema
- [x] 状态查询失败 / 通道不可用只降级显示，不影响上传、删除与批次
- [x] daemon 侧快照的单测：暂停 / 恢复与在途数量在快照中正确反映
- [x] 三平台 `CGO_ENABLED=0` 构建通过（红线：无 cgo 依赖）

## Comments

- 2026-12-19 实现提交 `dc957cf`。无新增依赖；不改 state schema。
- `control.Snapshot{paused,in_flight,files,queued,connected,reconnects}`；`Response.Data` 放宽为 `any`（`success` 的 nil 兜底维持契约）。
- `connected` 口径为事件式（掉线置 false、下次成功上传置 true），非实时 TCP 探测；已在代码注释说明。
