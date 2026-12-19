# 01: 只读查看配置（组 1：采集与连接）

**What to build:** 面板新增「配置」页，展示 **`general` / `watch` / `remote`**（约 41 项）各字段的当前值、类型 / 提示 / 默认值与生效分级 badge（`普通` / `需重启守护进程` / `需重启代理` / `未生效`）。打通「配置字段 schema 单一真源 → `GET /api/config` → 面板渲染」这条垂直路径。口令**值**永不出现；口令类字段只呈现「已设置 / 未设置」，其事实由运行中的守护进程回报。

**Blocked by:** None（can start immediately）

**Status:** implemented（面板/浏览器手工冒烟待人工；仓库无 CI，以本地 `make check` 三平台零 cgo 验证）

- [x] 配置模块提供字段 schema（类型 / 枚举选项 / 默认值 / 是否脱敏 / 生效分级），并以一致性测试约束
- [x] `GET /api/config` 返回 `general` / `watch` / `remote` 的当前值 + 字段 schema + 生效分级；端点要求 token 与同源
- [x] 页面与 API 均不出现明文口令；口令类字段只呈现「已设置 / 未设置」，该状态由守护进程经控制通道回报；守护进程未运行时显示「未知」
- [x] 面板新增「配置」页，按配置段分组渲染字段当前值、输入提示与分级 badge
- [x] 当前无运行时效果的字段（`remote.host_key_check`、`remote.passive`）被标注「未生效」
- [x] 面板 / API 失败只记日志，不影响上传 / 删除 / 批次
- [x] `go test ./...`、`go vet ./...`、三平台 `CGO_ENABLED=0` 构建全绿（红线：无 cgo 依赖）

## Comments

- 2026-12-19 实现本 ticket（M1 只读片段）。
  - `internal/config/schema.go`：字段 schema 单一真源（Type / Tier / Options / Secret / Hint）+ `Describe()` +
    `SecretVariables()`；值 / 默认值经反射取自 `Config` 结构，避免与结构漂移。
  - `internal/control`：控制通道新增 `secrets` 动词与 `SecretStatus`（按配置字段键回报口令环境变量是否已设置，不含任何值）；
    `Backend` 增加 `SecretStatus()`。
  - `internal/app`：`(*App).SecretStatus()` 读取守护进程自身环境（服务 env ≠ 用户会话 env）。
  - `internal/web`：新增 `GET /api/config`（token + 同源沿用既有安全中间件）；`Options.ConfigPath` 逐请求重读
    `ftpup.toml`；控制通道失败降级为「未知」并只记日志。口令值绝不进入响应。
  - 面板 `index.html` / `app.js` / `style.css`：新增「配置」页，按段分组渲染当前值 / 默认值 / 分级 badge / 提示
    （`title`），口令字段显示「已设置 / 未设置 / 未知」。
  - 测试：schema 一致性（每个 general/watch/remote toml 字段都有条目且分级符合素材）、
    控制通道 `secrets` 往返、`App.SecretStatus()`、`GET /api/config` HTTP 契约（含口令不泄露与降级）。
- 待人工冒烟：浏览器打开「配置」页看三组字段与 badge；守护进程停止时口令状态显示「未知」。
- 范围说明：软校验（软警告）与 `POST /api/config` / `reload` 属后续 ticket（02–04）。
- Review 后记（`fda3438`）：
  - README / 示例配置里**新增 `/api/config` 端点与「配置」页**的说明按 feature 计划归 ticket **07（docs-and-permissions）**，
    本 ticket 未改（面板在 M1 仍为只读，README「只读面板」表述不与之矛盾）。
  - 软校验（软警告）按 ticket 边界归后续 ticket。
  - `general.*` 的生效分级：素材（`material.md`）记录其被守护进程**与**代理共同消费，但 spec
    （`spec.md` Implementation Decisions）将其归 `daemon-restart`；badge 模型没有「双进程」档，故 schema 依 spec。
