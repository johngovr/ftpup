# 04: 配置级重载：守护进程立即生效

**What to build:** 控制通道新增 `reload` 指令——守护进程收到后重读配置文件、校验并**替换内存中的配置**（不重建扫描器 / 连接工厂 / 日志器 / 邮件发送器 / 控制服务），并回报 `applied` / `restart_required`；失败则内存配置不变。可独立验证：直接经控制通道发 `reload`，观察 hot 字段行为变化。

**Blocked by:** 02 只读查看配置（组 2：投递与界面）

**Status:** implemented

- [x] 控制通道新增 `reload` 指令，响应沿用 `{"ok","message","data"}` 契约
- [x] 守护进程收到 `reload` 后重读文件、校验并替换内存配置
- [x] `reload` 不重建扫描器 / 连接工厂 / 日志器 / 邮件发送器 / 控制服务等构造时快照的对象
- [x] `data` 回报 `applied` 与 `restart_required`，与字段生效分级一致（`hot` → `applied`；`daemon-restart` → `restart_required`）
- [x] 校验失败或读文件失败 → `ok=false` 且内存配置保持不变
- [x] 可直接经控制通道验证：`hot` 字段改动在 `reload` 后行为改变
- [x] `go test ./...`、`go vet ./...`、三平台 `CGO_ENABLED=0` 构建全绿

## Comments

- 2026-12-20 实现本 ticket（M3 配置级重载，守护进程立即生效）。
  - `internal/control/control.go`：新增 `Reload Command = "reload"` 并纳入 `ParseCommand`；`Backend`
    增 `Reload() (ReloadResult, error)`；`handle` 增 `case Reload`（成功 → `success("config reloaded", res)`，
    失败 → 沿用 `failure` 即 `ok=false` + 消息 + 空对象）。新增 `ReloadResult{Applied, RestartRequired []string}`
    （JSON key `applied` / `restart_required`，字段 key 用 dotted config key）。
  - `internal/app/app.go`：
    - `App.cfg` 由 `*config.Config` 改为 `sync/atomic.Pointer[config.Config]`，新增访问器 `config()`；
      替换配置一律 `cfg.Store`，**从不原地改** Config，故 worker / 控制服务 goroutine 并发读取不再有数据竞争
      （用 `go test -race` 验证）。原 44 处 `a.cfg.X` 改为 `a.config().X`；`New` 改为 `a.cfg.Store(cfg)`。
    - 新增 `App.SetConfigPath(path)`（由 `cmd/ftpup/main.go` 在 `app.New` 后、`service.Run` 前用
      `config.ResolveConfigPath` 得到的启动 `cfgPath` 注入）；`Reload()` 复用 `config.Load(path)`
      重读**启动时的同一个文件**，保持 `Dir`/相对路径语义一致。**不重建** scanner / factory / logger /
      mailer / 控制服务：`a.scan`、`a.factory`、`a.log`、`a.mail` 一律未动，`remote.concurrency` 等
      构造期字段不进 `applied`。
    - `reloadDiff(old, new)`：用 `config.Describe()`（schema 单一真源，含 `Tier`）比较新旧逐字段值，
      `TierHot` → `applied`，`TierDaemonRestart` → `restart_required`；不手写字段清单，避免与 schema 漂移。
  - 失败路径：`config.Load` 报错（语法 / 未知字段 / `validate()`）或未设置配置路径 → 返回 error，
    `a.cfg` **不改动**。
  - 关键决策：
    1. **watch 根按软警告处理**：`Reload` 调 `ResolveWatchRoots`，有效则 `ApplyWatchRoots` 以维持
       `preserve_relative_path` / `failed_dir` 的启动布局；无有效根时只记 warn、不判失败——因为 scanner
       本就不重建、`watch.*` 属 `daemon-restart`，符合 spec「机器事实为软警告、不阻塞」的分级。
    2. **agent / no-op 字段不出现在结果里**：`ui.*`、`notify.min_interval`（agent-restart）与
       `host_key_check` / `passive`（no-op）既非 daemon 热生效也非 daemon 重启项，故 `applied` /
       `restart_required` 均不含；面板可据自身 schema（`GET /api/config` 的 tier）另行呈现「需重启代理」。
    3. **`reload` 不经 Run 循环**：替换配置只换原子指针、不触碰 Run 循环状态，故 `Reload()` 不依赖
       daemon 是否 running（与 `pause/resume` 的 `enqueue` 语义不同）。
  - 测试（只断言外部行为）：
    - `internal/control/control_test.go`：`ParseCommand("reload")` 被识别；派发器含 `Reload`；
      `TestReloadRoundTrip` 覆盖真实传输往返（`fakeBackend`）并断言 `applied` / `restart_required`
      的 wire 形状；`TestReloadReportsFailure` 锁失败为 `ok=false` + 非空消息 + 数据对象。
    - `internal/app/reload_test.go`：写一个最小可运行 `ftpup.toml` → 按 `run` 的启动方式加载
      （`Load` + `ResolveWatchRoots` + `ApplyWatchRoots`）→ 改盘后 `Reload()`：断言
      `remote.base_path` / `delete.enabled` / `report.batch_size` 进入 `applied`，`remote.concurrency`
      进入 `restart_required`，`ui.listen` / `notify.min_interval` 两者皆无；并实际上传断言
      远端路径由 `/upload/a.txt` 变为 `/archive/a.txt`、内存 `delete.enabled`/`report.batch_size` 已替换。
      `TestReloadFailureKeepsConfig`（未知字段、文件缺失两种失败）断言报错、结果为空、`remotePath`
      与内存 `base_path` 不变；`TestReloadWithoutConfigPathFails` 断言未注入路径时失败。
  - 证据：`GOROOT=/home/ctyun/sdk/go make check` 全绿——gofmt / vet / `go test ./...`（含
    control、app 等全部包通过）/ 三平台 `CGO_ENABLED=0` 交叉编译 / `check-scratch`；
    `go test -race ./internal/app/,-run Reload` 与 control 对应用例无竞态。
- 遗留 / 风险：
  - `Reload` 采用 `atomic.Pointer` 替换，单次操作的多个步骤（如 `process` 内多次 `a.config()`）
    可能跨越一次 reload、取到新旧混合的字段值；这是「下一轮即生效」的既有语义，且无数据竞争，
    未做整段配置快照以控制改动面。
  - `SetConfigPath` 是普通字段，约定在 `Run` 前调用；若未来在运行中改路径需另行加锁。
  - 面板「保存后自动发 `reload` / 横幅 / 重启服务按钮 / 只看需重启项筛选」属 ticket 05，本 ticket 未越界。
