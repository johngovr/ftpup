# 02: 只读查看配置（组 2：投递与界面）

**What to build:** 把字段 schema 与「配置」页渲染扩展到 **`delete` / `report` / `history` / `notify` / `ui` / `control` / `smtp`**（约 21 项），并补上**全量一致性测试**（每个 toml 字段都有 schema 条目）。完成后「配置」页可完整只读浏览全部配置段。

**Blocked by:** 01 只读查看配置（组 1：采集与连接）

**Status:** implemented（面板/浏览器手工冒烟待人工；仓库无 CI，以本地 `make check` 三平台零 cgo 验证）

- [x] schema 与 `GET /api/config` 覆盖 `delete` / `report` / `history` / `notify` / `ui` / `control` / `smtp` 全部字段及其生效分级
- [x] 「配置」页完整渲染全部配置段，无缺字段
- [x] 一致性测试断言每个 toml 字段都有 schema 条目且分级正确（防止 schema 与配置结构漂移）
- [x] `go test ./...`、`go vet ./...`、三平台 `CGO_ENABLED=0` 构建全绿

## Comments

- 2026-12-20 实现本 ticket（M1 只读片段收尾，覆盖全部配置段）。
  - `internal/config/schema.go`：`schemaSections` 新增 `delete` / `report` / `history` / `notify` /
    `ui` / `control` / `smtp` 七段共 26 项，值 / 默认值仍经既有反射从 `Config` 取，不与结构漂移；
    Section 标题新用「删除 / 报告 / 历史 / 通知 / 界面 / 控制 / 邮件」，与前六段「常规 / 监控 / 远程」同风格。
  - 分级严格按 spec Implementation Decisions 与 `material.md`：`delete` 三项、`report` 非 delivery 四项、
    `history.retention_days`、`notify.enabled/events/include_skipped` 归 `hot`；`report.delivery`、`smtp.*`、
    `control.enabled` 归 `daemon-restart`；`ui.enabled/listen/open_browser/tray`、`notify.min_interval` 归
    `agent-restart`。`control.enabled` 素材记为「daemon + agent 双进程」，badge 模型无「双进程」档，依 spec 取
    `daemon-restart`（与 01 对 `general.*` 的处置一致）。
  - 口令类 `*_password_env`（含新增 `smtp.password_env`）仍是 secret 标记的**普通可编辑项**，值是环境变量名，
    归 `daemon-restart`；`SecretVariables()` 自动纳入 `smtp.password_env`，daemon 经控制通道回报其 set/unset。
    `notify.events` 为字符串列表但记 `options: [file,batch]` 以便后续编辑控件/校验取用。
  - `internal/config/schema_test.go`：把 01 只覆盖 general/watch/remote 的 `groupOneSections` / `groupOneTiers`
    升级为**全量一致性测试**——段清单改为反射 `Config` 顶层表（新增表即漏测），分级表扩为全量 `configTiers`；
    新增反向校验（schema 不得多段/少段、每个分级键必须被暴露），`TestSchemaDefaultsAndTypes` 补组 2 的类型/默认值样本。
  - `internal/web/config_test.go`：`GET /api/config` 断言全部 10 段均渲染且每段非空；新增组 2 字段值 + 分级用例
    （含 `ui.*`=agent-restart、`control.enabled`=daemon-restart、`notify.min_interval`=agent-restart）；
    新增口令变量名字段 metadata 用例（secret=true、tier=daemon-restart、value=变量名）；`smtp.password_env`
    并入 set/unset 断言。
  - 前端 `internal/web/assets/{app.js,index.html,style.css}`：已按 `data.sections` 泛化渲染（标题取自
    `section.title`），无需改动即可完整呈现新增段。
  - 证据：`GOROOT=/home/ctyun/sdk/go make check` 全绿——gofmt / vet / `go test ./...`（config、web 等全通过）/
    三平台 `CGO_ENABLED=0` 交叉编译 / `check-scratch`。
- 遗留 / 风险：软校验（软警告）、`POST /api/config`、控制通道 `reload` 仍属后续 ticket（03–04），本 ticket 未越界；
  浏览器手工冒烟「配置」页看全部 10 段与 badge 仍待人工执行。
