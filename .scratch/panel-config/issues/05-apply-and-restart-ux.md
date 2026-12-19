# 05: 生效与重启 UX

**What to build:** 保存后把生效结果讲清楚——顶部横幅汇总「已热生效 N 项 / 需重启守护进程 M 项 / 需重启代理 K 项」；需重启守护进程时提供「重启服务」按钮（复用进程级控制，无权限置灰说明原因）；代理字段提示手动重启代理；提供「只看需重启项」筛选。

**Blocked by:** 03 编辑并保存配置（保注释写回）、04 配置级重载：守护进程立即生效

**Status:** implemented

- [x] 保存成功后顶部横幅汇总「已热生效 N / 需重启守护进程 M / 需重启代理 K」
- [x] 需重启守护进程时提供「重启服务」按钮，复用进程级控制；无权限时置灰并说明原因
- [x] 代理字段（`ui.*`、`notify.min_interval`）保存后提示「需重启代理生效」
- [x] 提供「只看需重启项」筛选
- [x] 守护进程未运行或控制通道不可用时提示「已保存，下次启动生效」，不回滚文件
- [x] `go test ./...`、`go vet ./...`、三平台 `CGO_ENABLED=0` 构建全绿

## Comments

- 2026-12-20 实现本 ticket（M3 生效与重启 UX）。**纯前端改动**，后端复用 ticket 03/04 的既有端点
  （`POST /api/config`、`POST /api/control`（`cmd:"reload"`）、`GET/POST /api/service`），未新增 Go 代码
  或测试断言（无 JS 测试框架，属人工冒烟范畴）：
  - `internal/web/assets/index.html`：配置页顶部新增横幅区 `#config-banner`（`#config-banner-summary`
    汇总 + `#config-banner-agent` 代理提示 + `#config-restart` 行含 `#config-restart-service` 按钮与
    `#config-restart-note` 原因）；控制条新增「只看需重启项」复选框 `#config-only-restart`。
  - `internal/web/assets/app.js`：
    - `saveConfig` 保存成功后先 `loadConfig()` 重建页面，再调 `applyConfigAfterSave(editedKeys)`；
      后者经 `sendControl("reload")` 触发生效并把 `applied`/`restart_required` 以横幅呈现。
      N=`applied`.length，M=`restart_required`.length，K=本次 edit 集合中 `tier==="agent-restart"`
      的字段数（`ui.*`、`notify.min_interval`）——由前端用上一次 `GET /api/config` 的 schema `tier`
      自行计算，因为 reload 响应只含 daemon 侧字段（ticket 04 明确 agent/no-op 不入结果）。
    - `sendControl` 返回值扩展为 `{status, ok, message, data}`（`runControl` 兼容）。
    - `showApplyBanner`：横幅文案「已热生效 N 项 / 需重启守护进程 M 项 / 需重启代理 K 项」；
      K>0 时额外显示「需重启代理生效：<keys>」（满足验收 3）；M>0 才显示「重启服务」按钮。
    - `refreshRestartButton`：`GET /api/service` 后按 `controllable` 置灰，`reason` 写入 note。
    - `restartService`：复用进程级控制以 `stop`→`start` 组合重启守护进程（见下决策）。
    - `applyRestartFilter`：勾选后隐藏非 `daemon-restart`/`agent-restart` 行（`tr.dataset.tier` 标记），
      整段无命中时隐藏该段；`renderConfig` 每次渲染后重放筛选以保留勾选状态。
    - 降级路径：`sendControl` 抛错、HTTP 503（控制通道关闭）、HTTP 502（通道不可用）都提示
      「已保存，下次启动生效（…）」；reload 返回 `ok=false`（daemon 侧校验失败）则提示
      「已保存，但配置重载失败：<message>」。保存本就已落盘，面板从不回滚文件。
  - `internal/web/assets/style.css`：横幅边框、代理提示与筛选标签样式。
  - 关键决策：**未在后端新增 `restart` 动作**，而由前端 `stop`→`start` 组合——`handleServiceAction`
    对每次动作都复用同一 `controllable` 检查（无权限直接 403），本地两次请求足够原子可见；且既有
    `TestServiceActionRejectsUnknownAction` 正是以 `"restart"` 作为「未知动作」样本，新增该动作会改写
    这一既有测试契约，故二选一取前端方案。
  - 证据：`GOROOT=/home/ctyun/sdk/go make check` 全绿——gofmt / vet / `go test ./...`（含 `internal/web`
    6.3s，资产以 `go:embed` 编译）/ 三平台 `CGO_ENABLED=0` 交叉编译 / `check-scratch`；另用
    `node --check internal/web/assets/app.js` 验证 JS 语法。
- 遗留 / 风险（待人工浏览器冒烟）：
  - 保存 → 横幅计数 → 「重启服务」置灰/可点 → 「只看需重启项」筛选 → 守护进程停止时「下次启动生效」
    这整条链路无自动化断言，需人工走查。
  - `stop`→`start` 之间若 `stop` 成功而 `start` 失败，守护进程会停留在已停止状态，面板会显式报
    「重启失败（启动）」，不静默；这是复用进程级控制的固有非原子性。
  - 仅在 `M>0` 时查询 `/api/service`（一次额外请求）；若期间权限变化，按钮状态可能在下次保存时刷新。
  - README / 示例配置 / AC / 权限边界文档按计划归 ticket 06，本 ticket 未越界。
