# 配置路径发现、validate 命令与 watch 根目录回退

## Status

accepted

## Context

ADR-0002 把 `watch.dir` 与 `watch.dirs` 定为互斥，两者同时设置直接报错。实际部署中更常见的诉求是：优先用 `dirs` 里的多个目录，某条写错或挂载缺失时不要让整份配置失效，而是跳过无效项、回退到 `dir`，至少保留一个有效根。同时，配置文件路径在 `run` / `install` 中各自硬编码 `ftpup.toml`，缺少独立的校验入口，显式 `-config` 指向不存在文件时错误信息也不够直接。

## Decision

1. **配置路径发现**：新增 `config.ResolveConfigPath(explicit)`。显式 `-config` 必须是已存在的普通文件，否则退出码 2，不做静默回退。未指定时按 `./ftpup.toml` → `<exe-dir>/ftpup.toml` 顺序查找，cwd 与 exe 目录相同则去重。`run` / `install` / `validate` 共用该逻辑，并返回来源（flag/cwd/exe）用于日志与输出。

2. **validate 子命令**：`ftpup validate [-config path] [-env]` 执行语法校验、watch 根文件系统校验，`-env` 时额外检查必需口令环境变量。退出码沿用 `0/2/3`。`install` 仍只做语法校验，允许先装服务、后挂载数据目录。

3. **watch 根优先级与回退**：新增 `Config.ResolveWatchRoots()`。`watch.dirs` 优先；不存在、非目录的条目记为 `RootIssue` 并跳过（空项与重复项在 `Load` 归一化时已静默丢弃）；只要仍有有效项就使用这些项，`watch.dir` 被忽略；`watch.dirs` 为空或全部无效时回退 `watch.dir`；两者都没有有效项则报错（退出码 2）。

4. **校验时机**：`config.Load` 只做语法与路径归一化（过滤空串、转绝对、去重），不做文件系统存在性检查，保持示例配置跨平台可加载、允许目录挂载晚于进程启动。存在性检查放在启动流程与 `validate` 命令。

5. **失败目录默认值**：`remote.failed_dir` 未显式配置时，在根解析完成后基于**第一个有效根**重算，避免 `dirs` 回退 `dir` 后失败目录指向错误位置。`Config` 用未导出的 `failedDirExplicit` 记录是否显式配置。

## Considered Options

- **保持互斥并报错**：行为最严格，但一条无效的 `dirs` 会让整份配置无法启动，与需求相反。
- **在 Load 阶段检查目录存在性**：错误更早暴露，但会破坏示例配置在不同平台的加载，也不适合挂载延迟的部署。
- **任一 `dirs` 项无效即整表回退**：更保守，但一条笔误会丢掉整组目录；选择跳过无效项、保留有效子集。
- **引入系统级默认路径（/etc/ftpup、ProgramData）**：用户明确选择只查 cwd 与可执行文件目录，避免运行位置隐式影响行为。

## Consequences

- `watch.dir` 与 `watch.dirs` 可同时存在；语义从“互斥”变为“优先级 + 回退”，ADR-0002 的对应决策被取代。
- 启动日志会列出被忽略的无效根；`validate` 输出同样可见。
- 相对 watch 路径继续相对进程工作目录解析；相对 `log_file` / `state_db` / `failed_dir` / `key_path` 仍相对配置文件目录。
- `install` 不检查根目录存在性，服务启动时才失败并给出明确原因。
- 运行期根目录被删除不会触发重新解析，仍由 scanner 告警，需重启生效。
