# 03: 通知节流、过滤与失败优先

**What to build:** 批量上传时通知不刷屏：`min_interval` 窗口内的单文件事件合并成一条“已上传 N 个文件，共 X”；失败事件绕过合并立即显示；批次事件不合并。`include_skipped` 与 `events` 配置生效；显示失败最多重试 3 次后停止。

**Blocked by:** 01（单文件完成通知（端到端））、02（批次汇总通知）

**Status:** implemented

- [x] `notify.min_interval`（默认 `5s`）内的多个单文件事件合并为一条汇总 toast，含文件数与总大小
- [x] 失败事件不参与合并，立即显示
- [x] batch 事件不参与合并
- [x] `notify.include_skipped = false`（默认）时 `skipped_same` / `skipped_exists` 不产生事件；设为 `true` 时产生
- [x] `notify.events` 未列出的类型不产生事件
- [x] `notify.enabled = false` 时 daemon 不写任何事件
- [x] 显示失败的事件留待下轮重试，`attempts` 达到 3 后标记为已处理
- [x] 用假 Display 实现覆盖合并、失败优先与重试上限的测试通过
