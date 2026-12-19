# 04: 配置级重载：守护进程立即生效

**What to build:** 控制通道新增 `reload` 指令——守护进程收到后重读配置文件、校验并**替换内存中的配置**（不重建扫描器 / 连接工厂 / 日志器 / 邮件发送器 / 控制服务），并回报 `applied` / `restart_required`；失败则内存配置不变。可独立验证：直接经控制通道发 `reload`，观察 hot 字段行为变化。

**Blocked by:** 02 只读查看配置（组 2：投递与界面）

**Status:** ready-for-agent

- [ ] 控制通道新增 `reload` 指令，响应沿用 `{"ok","message","data"}` 契约
- [ ] 守护进程收到 `reload` 后重读文件、校验并替换内存配置
- [ ] `reload` 不重建扫描器 / 连接工厂 / 日志器 / 邮件发送器 / 控制服务等构造时快照的对象
- [ ] `data` 回报 `applied` 与 `restart_required`，与字段生效分级一致（`hot` → `applied`；`daemon-restart` → `restart_required`）
- [ ] 校验失败或读文件失败 → `ok=false` 且内存配置保持不变
- [ ] 可直接经控制通道验证：`hot` 字段改动在 `reload` 后行为改变
- [ ] `go test ./...`、`go vet ./...`、三平台 `CGO_ENABLED=0` 构建全绿
