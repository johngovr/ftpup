# 03: 编辑并保存配置（保注释写回）

**What to build:** 「配置」页由只读变为可编辑——每个字段按类型给合适控件（文本 / 数字 / 开关 / 枚举下拉 / 可编辑下拉）与输入提示，编辑时**即时校验**；点保存把改动以**保注释定点替换 + 原子写**写回 `ftpup.toml`。口令值仍不可写。

**Blocked by:** 02 只读查看配置（组 2：投递与界面）

**Status:** implemented

- [x] 「配置」页字段可编辑，按类型给合适控件与输入提示
- [x] 即时校验：语法 / 枚举 / 范围 / 必填为硬错误（阻塞保存）；机器事实（目录存在 / 可写等）为软警告（不阻塞）
- [x] 保存以保注释定点替换写回，保留原有注释与排版
- [x] 保存为原子写（临时文件 + rename）：失败时原文件不变
- [x] 保存前检测文件被外部改动，要求确认覆盖，绝不静默覆盖
- [x] 无权限或校验失败时显式提示原因；口令值仍不可写
- [x] `POST /api/config` 要求 token 与同源
- [x] `go test ./...`、`go vet ./...`、三平台 `CGO_ENABLED=0` 构建全绿

## Comments

- 2026-12-20 实现本 ticket（M2 编辑并保存，保注释写回）。
  - `internal/config/edit.go`（新增）：保存的单一真源。
    - `ApplyEdits(path, edits)`：读原文件 → 逐键**保注释定点替换**（只换值，保留键间距、行内注释与排版；键缺失则在段内追加，段缺失则新建）→ 用 `parseConfig`（复用 `Load` 的语法 / 未知字段 / `validate()`）在**内存**校验 → 写同目录临时文件 → `os.Rename` 原子覆盖。校验或 IO 失败时删除临时文件、**原文件字节不变**；校验失败返回 `*ValidationError`。
    - `formatTOMLValue`：按 `schema.lookupField` 的 `Field.Type` 生成 TOML 字面量（string/enum 带引号并校验 options、bool 小写、int 原样、duration 校验后带引号、string-list 数组），是 JSON→TOML 的唯一入口；`Field`/`Describe()` 仍是 schema 真源，未另写字段表。
    - `Fingerprint(path)`：内容 sha256，供外部改动检测。
    - `ValidateEdits(path, edits)`：同一套硬校验但**不写目标**，供面板即时校验。
    - `Warnings(cfg)`：软警告 = `ResolveWatchRoots()` 跳过的无效 watch 根 + `remote.failed_dir` 父目录缺失/非目录；只提示不阻塞，符合既有「warn 不 fail」语义。
  - `internal/config/config.go`：把 `Load` 的 decode 后处理抽成 `finishConfig` + 新增内存态 `parseConfig`，让面板能在内存里复用同一套校验，避免另写一版规则（`Load` 对外行为与错误文案不变）。
  - `internal/web/api.go`：新增 `POST /api/config`（`mux.HandleFunc("POST /api/config", ...)`，沿用既有 `Host`/`Origin` + `X-FTPUP-Token` 中间件）。请求 `{edits, fingerprint, force, validate_only}`：
    - 无 `force` 时比对 `fingerprint`，缺失或不符 → **409**（`configConflictMessage`），绝不静默覆盖；确认（`force:true`）后才写。
    - 写失败按类区分：`IsValidationError` → **400**（附可读原因，文件不变）、`fs.ErrPermission` → **403**（`configPermissionMessage`，不泄露原始 OS 错误路径）、其他 → **500**。
    - `validate_only` → 200 + `{ok:false, message}`，只校验不落盘。
    - `GET /api/config` 新增 `fingerprint` 与 `warnings`（软警告经 GET 下发）。
  - `internal/web/assets/{app.js,index.html,style.css}`：把只读渲染改为按 `field.type` 生成控件（文本 / 数字 / 开关 / 枚举下拉 / 可编辑文本框）+ `title=Hint`；即时校验（客户端做类型/枚举的语法级检查，服务端 `validate_only`（250ms 防抖）返回范围/必填/跨字段的权威错误并回填到字段）、软警告展示、保存按钮（硬错误时置灰）、409 时 `confirm` 后以 `force` 重发、失败只写结果区并 `console.warn`，不影响上传/删除/批次。
  - 端口 `remote.port` 等仍走 `validate()`（默认端口 21 逻辑保留）。
  - 测试（只断言外部行为）：
    - `internal/config/edit_test.go`：保注释替换后注释/排版仍在、缺失键追加与新建段、5 类非法值枚举（enum/int 语法/range/必填/未知键）均原子失败且文件字节不变、`ValidateEdits` 无副作用、`Fingerprint` 随内容变化、`Warnings` 报缺失 watch 根与归档父目录。
    - `internal/web/config_write_test.go`：HTTP 契约——保存保注释（对比前后文本，注释行仍在、行数不变）、非法值 400 且文件不变、外部改动 409 且确认前不覆盖 / `force` 后成功、无写权限 403（root 下跳过）且消息非空、缺 token 401 / 异源 403、口令值不落入文件与响应而 `remote.password_env` 可改名、`validate_only` 不写文件、软警告展示且不阻塞保存、缺 ConfigPath 503。
  - 关键决策：硬校验复用 `config.parseConfig`（= `Load`）；即时校验由服务端 `validate_only` 提供权威结果（客户端仅做语法/枚举轻量提示），避免在 JS 里复制 `validate()` 规则（符合 ADR-0006 决策 2）；保注释写回只改值不动键间距/行内注释；外部改动检测用内容 sha256。
  - 证据：`GOROOT=/home/ctyun/sdk/go make check` 全绿——gofmt / vet / `go test ./...`（config、web 等全通过）/ 三平台 `CGO_ENABLED=0` 交叉编译 / `check-scratch`。
- 遗留 / 风险：`validate_only` 每次会在配置文件同目录落一个临时文件（防抖后删除），目录不可写时会以 403 形式反馈；软警告的「可写」只检查父目录存在与是否为目录，真正可写性仍在保存时由 OS 暴露；`reload` / 保存后 banner / 需重启筛选属 ticket 04–05，本 ticket 未越界；浏览器手工冒烟（编辑 -> 即时校验 -> 保存 -> 冲突确认）仍待人工执行。
