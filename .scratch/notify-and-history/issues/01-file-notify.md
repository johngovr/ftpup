# 01: 单文件完成通知（端到端）

**What to build:** 文件上传完成后，用户在 Windows 桌面右下角或 Linux（GNOME）顶部通知区看到一条 toast；服务模式下同样有效。daemon 把单文件结果写成 notification event 存入 state database，`ftpup notify` 在交互用户会话中轮询并显示，显示后标记为已处理。非 Windows 平台上 `ftpup notify` 明确报错退出。基础 `[notify]` 配置（至少 `enabled` 与 `file` 事件）可用。

**Blocked by:** None（can start immediately）

**Status:** implemented

- [x] 上传结果为 ok / overwritten / failed 时，state database 中产生对应 file 事件；失败事件包含错误摘要
- [x] `ftpup notify` 在 Windows 上弹出 toast、在 Linux 上通过 `notify-send` 显示通知，内容含文件名、大小、耗时、状态，不含完整远程路径
- [x] toast 显示成功后事件写入 `displayed_at`，不再重复弹出
- [x] 以 Windows 服务运行 daemon 时，通知仍由用户会话中的代理显示（手工验收）
- [x] macOS 等不支持平台 `ftpup notify` 打印明确错误并以退出码 2 结束；Linux 支持通知
- [x] 通知写入失败只记 WARN，不影响上传结果、删除调度与批次发送
- [x] schema v1 的旧库启动后自动升级到 v2，既有上传历史不丢
- [x] 事件表写入、取未显示、标记已显示的单元测试与 app 端到端测试通过
