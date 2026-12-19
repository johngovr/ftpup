# 02: 只读查看配置（组 2：投递与界面）

**What to build:** 把字段 schema 与「配置」页渲染扩展到 **`delete` / `report` / `history` / `notify` / `ui` / `control` / `smtp`**（约 21 项），并补上**全量一致性测试**（每个 toml 字段都有 schema 条目）。完成后「配置」页可完整只读浏览全部配置段。

**Blocked by:** 01 只读查看配置（组 1：采集与连接）

**Status:** ready-for-agent

- [ ] schema 与 `GET /api/config` 覆盖 `delete` / `report` / `history` / `notify` / `ui` / `control` / `smtp` 全部字段及其生效分级
- [ ] 「配置」页完整渲染全部配置段，无缺字段
- [ ] 一致性测试断言每个 toml 字段都有 schema 条目且分级正确（防止 schema 与配置结构漂移）
- [ ] `go test ./...`、`go vet ./...`、三平台 `CGO_ENABLED=0` 构建全绿
