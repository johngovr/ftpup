# 面板配置编辑与配置级重载

## Status

accepted

## Context

桌面面板（`internal/web`）目前是**只读**的：展示上传历史 / 每日统计 / 近期通知 / 运行
状态，控制仅限功能级（pause/resume/retry-now/flush-now）与进程级启停（ADR-0005）。运维
想改配置只能手工编辑 `ftpup.toml` 再重启服务，没有界面入口。本需求是在面板内**查看 /
修改 / 保存配置并立即生效**（对无法热生效的项退为重启生效）。

约束（沿用 ADR-0004/0005）：三平台 `CGO_ENABLED=0` 纯 Go 交叉编译（windows/amd64、
linux/amd64、linux/arm64）必须保持；**口令只从环境变量读、永不落配置文件 / 日志 / 邮件**；
面板只监听回环并要求随机 token + `Host`/`Origin` 校验；Windows 服务位于 session 0、
Linux 服务无会话总线，UI 只能在交互用户会话运行。

事实（决定本设计的关键点）：daemon 从不自己重读 TOML，全仓无 reload/SIGHUP；`app.App`
对配置**混读**——`scanner` / 连接工厂 / `logger` / `mailer` / 控制服务在构造时快照，
其余字段运行期活读。

## Decision

1. **范围与 UI**：面板新增「配置」tab，暴露**全部**配置项；按字段类型分配合适控件
   （输入 / 下拉 / 可编辑下拉），带输入提示并即时校验；口令**值**只读。
2. **单一真源**：字段 schema（类型 / 枚举 / 默认 / 是否脱敏 / 重启分类 / 校验）定义在 Go
   `config` 层，经 `GET /api/config` 下发「当前值 + schema」；前端只渲染，合法性校验复用
   `config.validate()`。
3. **口令**：口令**值**只读，显示「已设置 / 未设置」，其事实由 **daemon 经控制通道回报**
   （服务环境变量与用户会话环境变量可能不同）；`remote.password_env` /
   `key_passphrase_env` / `smtp.password_env` 是**变量名**，属可编辑的普通项。
4. **写回**：由面板（`ftpup agent` 进程）以**保注释定点替换**方式写 `ftpup.toml`，**原子写**
   （临时文件 + rename）；写前记录文件指纹，若被外部改动则提示确认覆盖。
5. **生效**：控制通道新增 `reload` 动词——daemon 重读文件、校验、**替换内存中的
   `a.cfg`**（不重建 scanner / 连接工厂 / logger / mailer），响应沿用
   `{"ok","message","data"}` 并回报 `{"applied":[…],"restart_required":[…]}`。**保存与
   reload 解耦**：写盘独立且永远落盘，reload 尽力而为（daemon 未运行则提示「下次启动
   生效」，不回滚文件）。
6. **生效分级与呈现**：字段分 `hot` / `daemon-restart` / `agent-restart` / `no-op`
   （`host_key_check`、`passive` 当前无运行时效果，标注「未生效」）；界面以字段 badge +
   保存后 banner 呈现，需重启时复用进程级控制提供「重启服务」（agent 字段提示重启代理）。
7. **校验分级**：语法 + `validate()` 全规则为**硬错误（阻塞保存）**；文件系统事实
   （watch 根存在 / 可写等）为**软警告**，与既有 `validate` / `ResolveWatchRoots`
   「warn 不 fail」一致。
8. **安全**：写端点沿用 `POST` + 同源 + token；保存失败（无权限 / 校验不通过）显式提示
   原因并保持原文件不变，无权限时置灰说明。

## Considered Options

- **面板继续只读**：被本需求否决。
- **把写操作交给 daemon / daemon 监听文件自动重载**：写操作移交 daemon 与「UI 在用户会话」
  矛盾；文件监听引入跨平台 fsnotify 复杂度与不确定时序；放弃。
- **元数据与校验放前端 JS**：会与 `config.go` 漂移，两套校验迟早不一致；放弃。
- **`reload` 失败回滚文件**：把配置落盘绑定到进程存活，脆弱（用户常在 daemon 未运行时
  离线改配置）；放弃。
- **整体重新 marshal 配置（丢注释）**：配置文件大量解释性注释是其一半价值；放弃。

## Consequences

- **取代 ADR-0005 中「面板只读」「无配置热加载」两条决策**；0005 其余决策仍有效。
- 新增配置 schema 需与 `Config` 结构保持同步（用一个测试保证每个 toml 字段都有条目）。
- `reload` 是新的配置级控制；`restart_required` 清单取决于构造时快照的字段，未来若把更多
  对象改为可重建，该清单会变化。
- 面板攻击面上升（新增写端点），安全校验沿用且需更谨慎。
- `/etc/ftpup/ftpup.toml` 常为服务账户 / root 所有，面板以桌面用户运行时保存会因权限失败，
  按决策 8 显式提示。
