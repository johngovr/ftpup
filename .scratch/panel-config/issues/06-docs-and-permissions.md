# 06: 收尾：文档与权限边界

**What to build:** 收口文档与边界：更新 README / 示例配置 / AC；验证 `/etc/ftpup` 等属 root 或服务账户时面板以桌面用户保存的失败与置灰行为；给出配置编辑手工冒烟清单。

**Blocked by:** 05 生效与重启 UX

**Status:** implemented

- [x] README「配置」「已知限制」更新：面板可编辑配置、配置级 `reload`、口令仍只读
- [x] 示例配置与帮助文本与新 schema 一致
- [x] 权限边界验证：`/etc/ftpup` 等 root / 服务账户所属文件的保存失败与置灰行为
- [x] 新增配置编辑手工冒烟清单（查看 / 编辑 / 保存 / reload / 重启）
- [x] 验收对照（AC）表更新
- [x] `go test ./...`、`go vet ./...`、三平台 `CGO_ENABLED=0` 构建全绿

## Comments

- 2026-12-20 实现本 ticket（M4 收尾：文档与权限边界）。**仅文档 + 一个测试断言强化**，功能代码未改。
  - `README.md`：
    - 「桌面面板」段：从「只读面板」改为「面板（含配置页）」——补「查看并编辑全部配置项（schema 驱动、即时校验、保注释原子写回 `ftpup.toml`）、口令值只读」，只读 JSON API 列表补 `/api/config` 与写端点 `POST /api/config`（沿用 token + 同源），并指向 `docs/adr/0006`。
    - 「本地控制通道」段：功能级动词列表补 `reload`（重读文件 / 校验 / 替换内存配置，回报 `applied` / `restart_required`；保存与生效解耦，daemon 未运行提示「下次启动生效」、不回滚文件）。
    - 「配置」段：新增「面板配置编辑」子节，列 10 个配置段与 5 类 badge（`普通` / `需重启守护进程` / `需重启代理` / `未生效` / `只读(口令)`），并指向 `docs/adr/0006`。
    - 「已知限制」：修正两处过时表述——原「无配置热加载」→「配置经控制通道 `reload` 热生效」；原「面板为只读：不能编辑配置或口令……」→「面板可编辑配置（口令值仍只读）、按生效分级分别热生效 / 重启 daemon / 重启 agent / 未生效」，并说明 `/etc/ftpup` 属 root / 服务账户时保存失败按「显式提示 + 重启按钮置灰」处理，注明该两条由 ADR-0006 取代。
    - 「日志与排障」：补「面板保存配置失败」三类可读原因（硬校验不通过、外部改动需确认覆盖、无写权限）与「面板『重启服务』置灰」原因（进程级无权限 / `control.enabled=false` / daemon 未运行）。
    - 「验收对照」：新增「面板配置编辑」小节，按 AC 列自动化覆盖（schema 一致性、`GET`/`POST /api/config`、`reload`、进程级 `controllable`）与手工项。
    - 「手工冒烟」：新增「配置编辑手工冒烟」——查看（10 段全字段与 badge、口令已设置/未设置、daemon 停止显示「未知」）/ 编辑（各类型控件、即时校验）/ 保存（保注释、原子写、冲突确认）/ reload（hot 生效、横幅 N/M/K）/ 重启服务（有权限生效、无权限置灰）/ 代理字段提示重启代理 /「只看需重启项」筛选。
    - 一并把「桌面代理」介绍（原「只读面板」）与「运行机制」9/10 条的「只读」措辞对齐到可编辑配置。
  - `ftpup.toml.example`：核对全部 schema 字段均被示例覆盖（逐字段比对 `internal/config/schema.go` 的 `schemaSections`，无缺漏）；更新注释与新语义一致——文件头说明可在面板「配置」页查看 / 编辑（口令值只读）并指向 README / ADR-0006；`host_key_check` / `passive` 标注「当前无运行时效果（未生效）」；`[control].enabled` 动词列表补 `reload`。默认值语义未变。
  - 权限边界验证（TDD：先补断言再验证）：
    - `internal/web/config_write_test.go` 的 `TestConfigSavePermissionDenied` 强化——模型取自 ADR-0006 的 `/etc/ftpup` 场景（文件可读、所在目录不可写）：断言 `POST /api/config` 返回 **403**、消息非空、**消息不含文件 / 目录路径与原始 OS 错误**（`permission denied` / `operation not permitted`）、且**原文件字节不变**（由 `strings.Contains` 收紧为逐字节相等）。ticket 03 已覆盖同一 403 + 文件不变的断言，此处只在其上补「消息为固定可读文案、不泄露路径」并收紧字节不变，未重复造测试（口令不落文件 / 响应另有 ticket 03 的 `TestConfigSaveNeverWritesSecretValue`）。
    - 进程级无权限：复用既有 `internal/web/service_test.go` 的 `TestServiceReportsUncontrollableReason`（`GET /api/service` 的 `controllable=false` + `reason`）与 `TestServiceActionRejectedWhenUncontrollable`（动作被拒），二者即面板「重启服务」置灰（`refreshRestartButton` 依 `controllable`/`reason`）所依赖的外部契约，未新增测试。
  - `.scratch/panel-config/spec.md`：顶部状态由 `ready-for-agent` 改为 `implemented（M1–M4 全部交付于分支 ui；浏览器/真机手工冒烟待人工）`，`分支` 由「（待定）」改为 `ui`（与 `.scratch/desktop-ui/spec.md` 写法一致）。
  - 证据：`GOROOT=/home/ctyun/sdk/go make check` 全绿——gofmt / `go vet ./...` / `go test ./...`（`internal/web`、`internal/config` 等全部通过）/ 三平台 `CGO_ENABLED=0` 交叉编译 / `check-scratch`。
  - 遗留 / 风险（待人工冒烟）：`reload` 后横幅计数、「重启服务」置灰与 `stop→start` 组合、外部改动确认覆盖、daemon 停止时「下次启动生效」整条链路仍无自动化断言（仓库无 JS 测试框架），须按 README「配置编辑手工冒烟」在浏览器 / 真机走查；`TestConfigSavePermissionDenied` 在 root 下跳过（root 绕过目录权限），CI / 本地以非 root 运行时才生效。

