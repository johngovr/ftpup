# 07: 文档、样例与 ADR

**What to build:** 用户能从文档完整了解通知与查询能力：如何配置、如何自启动代理、如何查询与统计、有哪些限制；ADR 记录通知架构的关键取舍。

**Blocked by:** 01（单文件完成通知（端到端））、02（批次汇总通知）、03（通知节流、过滤与失败优先）、04（通知代理自启动与单实例）、05（历史查询 `ftpup history`）、06（统计 `ftpup stats`）

**Status:** implemented

- [x] README 增加 `notify` / `history` / `stats` 子命令说明、`[notify]` 配置项、运行机制、排障与已知限制更新
- [x] `ftpup.toml.example` 增加 `[notify]` 段并注明 Windows/Linux 生效
- [x] GLOSSARY 与最终实现术语一致
- [x] ADR-0004 记录：session 0 / 无会话总线约束、daemon 落事件 + 用户会话代理、PowerShell 与 notify-send 显示、DB 事件表与节流取舍
- [x] 手工冒烟步骤写入文档：前台与服务两种模式下各看到一次单文件与批次通知
- [x] `go test ./...`、`go vet ./...`、三平台 `make dist` 全部通过
