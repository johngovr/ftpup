# Spec: 面板配置编辑与配置级重载

- 状态: implemented（M1–M4 全部交付于分支 ui；浏览器/真机手工冒烟待人工）
- 日期: 2026-12-19
- 关联: `.scratch/panel-config/material.md`（逐字段生效分类与 file:line 证据）、
  `docs/adr/0006-panel-config-editing.md`、`docs/adr/0005-desktop-panel-and-control-channel.md`
- 分支: ui

## Problem Statement

运维已经能在桌面面板里查看上传历史 / 每日统计 / 近期通知 / 运行状态，也能暂停 / 恢复
/ 立即重试 / 立即上报以及启停服务，但想改配置仍只能手工编辑 `ftpup.toml` 再重启服务：
面板里没有配置入口，改完也不清楚哪些改动会立即生效、哪些必须重启；口令安全又要求
界面上绝不能读写明文。

## Solution

面板新增一个「配置」页，把 `ftpup.toml` 的全部配置项以当前值展示，并按字段类型给出
合适的编辑控件（文本 / 数字 / 开关 / 枚举下拉 / 可编辑下拉）与输入提示，编辑时即时校验。

- **口令值只读**：只显示「已设置 / 未设置」，其事实由运行中的守护进程回报（服务环境变量
  与用户会话环境变量可能不同）；口令**变量名**（如 `FTPUP_FTP_PASSWORD`）是可编辑的普通项。
- **保存**：以**保注释**的方式把改动定点写回 `ftpup.toml`，原子写（临时文件 + rename）；
  保存与生效解耦，文件永远落盘。
- **生效**：保存后经控制通道的 `reload` 指令让守护进程重读文件、校验并替换内存中的配置，
  回报「哪些字段已热生效 / 哪些需重启守护进程 / 哪些需重启代理」；需重启时复用进程级控制
  提供「重启服务」（无权限则置灰说明原因，代理字段提示手动重启代理）。
- **分级呈现**：字段标注 `普通` / `需重启守护进程` / `需重启代理` / `未生效`；`未生效`
  指当前无运行时效果的字段。
- **失败处理**：无权限或校验不通过时显式提示原因、原文件不变。

## User Stories

1. As an operator, I want 一个「配置」页列出当前生效的全部配置项及其值, so that 我不用去
   翻配置文件就知道现在跑的是什么设置。
2. As an operator, I want 每个字段按类型给出合适的编辑控件, so that 我不用记每种值的格式。
3. As an operator, I want 每个字段带提示 / 单位 / 默认值, so that 我知道该填什么。
4. As an operator, I want 编辑时立即得到合法性反馈（语法 / 枚举 / 范围 / 必填）, so that 我
   在保存前就能改错。
5. As an operator, I want 把改动保存到 `ftpup.toml`, so that 变更持久化、下次启动仍在。
6. As an operator, I want 保存后看到「哪些字段立即生效、哪些需重启守护进程、哪些需重启代理」,
   so that 我知道还需不需要重启、重启谁。
7. As an operator, I want 保存后一个汇总横幅显示本次 applied / restart_required, so that 我
   一眼看到结果。
8. As an operator, I want 需重启时能一键「重启服务」, so that 需要重启的改动立刻生效。
9. As an operator, I want 无权限时按钮置灰并说明原因, so that 失败的点击不会静默。
10. As an operator, I want 保存后配置文件里的注释与排版保留, so that 我手写的说明不会丢。
11. As an operator, I want 面板与 API 永不出现明文口令, so that 口令不泄露。
12. As an operator, I want 当前无运行时效果的字段被标注「未生效」, so that 我不会被误导以为
    改了有作用。
13. As an operator, I want 能编辑口令**变量名**（`*_password_env`）, so that 我能切换口令来源。
14. As an operator, I want 保存时若文件被外部改动过就提示我确认覆盖, so that 我不会误删别人
    刚做的修改。
15. As an operator, I want 守护进程未运行时保存仍然成功并提示「下次启动生效」, so that 我能
    离线改配置。
16. As an operator, I want 能按「只看需重启项」筛选字段, so that 我能聚焦要重启的部分。
17. As an operator, I want 保存端点同样要求 token 与同源, so that 只有本机能改我的配置。
18. As an operator, I want 校验失败时原文件保持不变, so that 我不会写出一个坏配置。
19. As a maintainer, I want 配置字段元数据与校验只有一个真源, so that 面板不可能接受一个守护
    进程会拒绝的值。
20. As a maintainer, I want `reload` 不重建已经运行的对象, so that 行为可预期、不引入半截状态。
21. As a maintainer, I want `reload` 失败时内存配置不变, so that 上传 / 删除 / 批次不受影响。
22. As a maintainer, I want 面板与 API 失败只记日志、不影响上传 / 删除 / 批次, so that 一个
    界面功能不会影响传输。
23. As a maintainer, I want 三平台 `CGO_ENABLED=0` 交叉编译保持, so that 现有构建矩阵不变。
24. As a maintainer, I want 一个测试保证 schema 不漏字段, so that schema 不会与配置结构漂移。

## Implementation Decisions

**范围与 schema（单一真源）**

- 暴露**全部**配置项（`general` / `watch` / `remote` / `delete` / `report` / `history` /
  `notify` / `ui` / `control` / `smtp`）。
- 字段 schema（类型 / 枚举选项 / 默认值 / 是否脱敏 / 生效分级 / 校验规则）定义在**配置模块**
  内，作为单一真源；面板经 `GET /api/config` 拿到「当前值 + schema」后只负责渲染。
- 合法性校验复用配置模块既有的 `Load` + `validate()` 逻辑。

**字段生效分级**（逐字段清单见 `material.md`）

- `hot`（可热生效，约 20 项）：`remote` 的 `base_path` / `preserve_relative_path` /
  `exist_policy` / `atomic_upload` / `mtime_tolerance_seconds` / `stall_timeout_seconds` /
  `retries` / `retry_backoff`；`delete.enabled` / `after_upload` / `retry_interval`；
  `report.batch_size` / `idle_flush` / `flush_on_shutdown` / `csv_attachment`；
  `history.retention_days`；`notify.enabled` / `events` / `include_skipped`。
- `daemon-restart`：`watch.*`（全部，扫描器构造时快照）、`remote` 连接类
  （`protocol` / `host` / `port` / `user` / `auth` / `key_path` / `tls` /
  `insecure_skip_verify` / `connect_timeout_seconds` / `verify_retries` / `concurrency`）、
  `remote.failed_dir`、`report.delivery`、`smtp.*`、`general.*`、`control.enabled`
  （守护进程侧）。
- `agent-restart`：`ui.enabled` / `listen` / `open_browser` / `tray`、`notify.min_interval`、
  `control.enabled`（代理侧）。
- `no-op`（未生效）：`remote.host_key_check`、`remote.passive`——展示并标注「未生效」。

**口令**

- 口令**值**在面板与 API 中只读，仅呈现「已设置 / 未设置」与变量名；该事实由守护进程经
  控制通道回报，面板**不**自查本进程环境变量；守护进程未运行时显示「未知」。
- `remote.password_env` / `remote.key_passphrase_env` / `smtp.password_env` 是**变量名**，
  视为可编辑的普通项，归 `daemon-restart`。

**写回**

- 由面板进程以**保注释定点替换**方式改写 `ftpup.toml`：只替换被改动键的值，保留其余注释与
  排版。
- **原子写**：写临时文件再 rename；失败时原文件不变。
- 写前记录目标文件指纹（mtime + size 或内容 hash），写前再比对；若被外部改动过，提示用户
  确认覆盖，绝不静默覆盖。

**生效（控制通道 `reload`）**

- 控制通道新增 `reload` 动词。守护进程收到后：重读文件 → 校验 → 用新配置**替换内存中的
  配置**；**不重建**扫描器、连接工厂、日志器、邮件发送器、控制服务等构造时快照的对象。
- 响应沿用既有 `{"ok","message","data"}` 契约，`data` 为
  `{"applied":[…], "restart_required":[…]}`，列出已热生效与需重启的字段。
- 校验失败或读文件失败 → `ok=false`，**内存配置保持不变**。
- **保存与生效解耦**：写盘独立且永远落盘；`reload` 尽力而为，守护进程未运行或通道不可用
  时提示「下次启动生效」，不回滚文件。

**校验分级**

- 硬错误（阻塞保存）：语法错误、未知字段、`validate()` 的全部规则（枚举 / 必填 / 范围 /
  跨字段约束）。
- 软警告（不阻塞）：依赖机器事实的项（`watch.dir` / `watch.dirs` 是否存在、是否为目录、
  `failed_dir` 父目录可写等），与既有「warn 不 fail」语义一致。

**界面**

- 新增「配置」页（与 上传历史 / 每日统计 / 近期通知 / 控制 / 状态 并列）。
- 字段级 badge：`普通` / `需重启守护进程` / `需重启代理` / `未生效` / `只读(口令)`。
- 按配置段分组，提供「只看需重启项」筛选。
- 保存后顶部横幅汇总「已热生效 N 项 / 需重启守护进程 M 项 / 需重启代理 K 项」；需重启
  守护进程时复用**进程级控制**提供「重启服务」按钮；代理字段提示手动重启代理。

**安全**

- 新增写端点沿用 `POST` + 同源（`Origin` 匹配）+ 随机 token（`X-FTPUP-Token`）。
- 面板继续只监听回环地址。

**API 契约**

- `GET /api/config`：返回当前值 + 字段 schema + 生效分级；口令类字段以脱敏状态呈现。
- `POST /api/config`：提交改动；服务端复用 `validate()` 校验后原子写回；返回保存结果或
  明确的失败原因。
- 保存成功后面板按需经控制通道发送 `reload`，并把 `applied` / `restart_required` 呈现给用户。

## Testing Decisions

- **好测试**：只断言**外部行为**——HTTP 状态码与 JSON 契约、控制通道请求/响应、
  内存配置替换后的可观察行为；不测内部函数或结构。
- **面板 HTTP seam**（最高层）：`GET` / `POST /api/config` 经面板的 HTTP handler 测，用既有的
  `fakeControl` + 临时配置目录。覆盖：契约、口令脱敏、硬/软校验、保注释写回、原子性
  （失败不破坏原文件）、外部改动检测、权限/校验失败的可观察结果。
- **进程边界 seam**：`reload` 经控制通道的真实传输往返测（复用既有 `fakeBackend` 骨架）；
  配置应用入口在**守护进程核心**上测「换配置后 hot 字段行为改变、`restart_required` 被正确
  报告、失败不改内存」，复用既有 `newTestApp` / `FakeFS` / `fakeMailer`。
- **支撑单测**：配置 schema 一致性——断言每一个 toml 字段都有 schema 条目且分级正确，防止
  schema 与配置结构漂移。table-driven。
- **prior art**：面板测试见 `internal/web` 的 `fakeControl` / `panelWithControl` / HTTP handler
  测试；控制通道见 `internal/control` 的 `fakeBackend` 与客户端-服务端往返测试；守护进程见
  `internal/app` 的 `newTestApp` / `FakeFS` / `fakeMailer`；配置见 `internal/config` 的
  table-driven 测试与「示例配置可加载」测试。

## Out of Scope

- 口令**值**的编辑或落盘（永不做）。
- 守护进程监听配置文件自动重载（文件 watch / SIGHUP）。
- 原生 GUI 框架 / 非回环访问 / 远程管理。
- 多远程目标、多实例。
- 把更多构造时快照的对象改造为可重建（本次只替换内存配置）。
- 对机器事实（如不存在的 watch 目录）的自动修复。
- macOS 平台支持。

## Further Notes

- 本 feature 取代 ADR-0005 的「面板只读」与「无配置热加载」两条决策，落地为
  `docs/adr/0006-panel-config-editing.md`。
- 建议的 tracer-bullet 里程碑（供 `/to-tickets` 拆分）：
  - **M1** 配置 schema（单一真源）+ `GET /api/config` + 「配置」页只读渲染 + badge + 软校验。
  - **M2** `POST /api/config`：保注释定点替换 + 原子写 + 外部改动检测 + 服务端校验。
  - **M3** 控制通道 `reload` + 守护进程重读替换 + `applied` / `restart_required` 回报 +
    保存后横幅 + 复用进程控制「重启服务」。
  - **M4** 收尾：权限失败置灰、代理字段重启提示、README / 示例配置 / AC 更新。
- 逐字段 `hot` / `daemon-restart` / `agent-restart` / `no-op` 清单及代码证据见
  `.scratch/panel-config/material.md`。
- 主要风险：schema 与配置结构漂移（用一致性测试兜底）；`/etc/ftpup` 等目录属服务账户 / root
  时面板以桌面用户保存会因权限失败（按「显式提示 + 置灰」处理）。
</content>
