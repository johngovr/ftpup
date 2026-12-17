# 支持多监控目录、文件类型过滤与校验重试

## Status

accepted (the `watch.dir` / `watch.dirs` mutual-exclusion decision is superseded by ADR-0003)

> Note: ADR-0003 replaces the "two are mutually exclusive" rule with
> "`watch.dirs` wins, invalid entries are skipped, fall back to `watch.dir`".

## Context

原实现只有单个 `watch.dir`，`scanner.Config` / `app.remotePath` / `moveToFailed` 都以该单根为基准；上传队列只按 `ignore_patterns` 做黑名单排除，无法只接收指定类型的文件；完整性判定仅依赖 size+mtime 稳定性窗口；上传后只做一次 size 校验，遇到远程元数据延迟会误判失败。

本次需要回答并落地六个问题：默认监控目录、非默认 FTP 端口、写入完成判定、多目录、不同文件类型、上传成功判定。其中默认目录保持必填、非默认端口已支持，无需改动；其余四项按下述决策实现。

## Decision

1. **多监控目录**：新增 `watch.dirs []string`，与 `watch.dir` 二选一（同时设置直接报错）。`config.Load` 归一化为 `Watch.Dirs`，`Watch.Roots()` 作为唯一读取入口；`Dir` 保留为单根简写并镜像为 `Dirs[0]`。scanner 遍历每个根；`app.relativeToRoot` 按命中的根计算相对路径，未命中任何根时回退到文件名，避免产生 `../` 越界路径。`preserve_relative_path` 同时决定上传路径与 `failed_dir` 归档是否保留相对子路径，两者都基于命中的根，关闭时都按文件名平铺。

2. **文件类型过滤**：新增 `watch.include_extensions []string`，归一化为小写、带前导点、去重；空列表表示不过滤。scanner 在 regular/非零字节检查之后按 `filepath.Ext` 过滤。仅做扩展名匹配，不解析 MIME。

3. **写入完成判定增强**：新增 `watch.min_age_seconds`，文件 mtime 需满足最小年龄，且同时满足稳定性窗口，二者取交集。用于降低“写入方暂停后继续写”被误判的概率；未引入跨平台文件锁检测（不可靠且成本高）。

4. **上传成功判定增强**：新增 `remote.verify_retries`，上传后的 size 校验失败时按 0.5s 线性退避重试。默认 `0` 保持原有单次校验行为。仍以远程 size 为准，不做内容哈希（FTP 无标准化校验命令）。

## Considered Options

- **多实例替代多目录**：每个目录一个进程。放弃，状态库、报告与删除队列会分散，运维复杂。
- **glob 白名单 `include_patterns`**：比扩展名更灵活，但实现与文档成本更高；先以扩展名为 v1，后续可扩展。
- **文件锁 / 写入完成标记检测**：跨平台不可靠，放弃；以 `min_age` + 稳定性窗口组合替代。
- **强制校验和（sha256/md5）**：FTP 无标准命令，FTPS 的 XCRC/XMD5 非通用；仅在 SFTP 可部分支持，暂不引入，留待按需增量。

## Consequences

- 配置新增 4 个键；旧配置（仅 `watch.dir`）保持兼容，`Dirs` 归一化后 `Roots()` 返回单元素。
- `app` 的相对路径逻辑从“单根 `filepath.Rel`”改为“多根匹配”，文件落在所有根之外时回退文件名。
- `watch.dirs` 与 `watch.dir` 互斥、`include_extensions` 需带有效扩展名、`verify_retries >= 0` 均在配置校验期报错（退出码 2）。
- `verify_retries > 0` 会为校验失败的尝试增加最多 `0.5s × (1+…+n)` 的等待，仅在校验失败路径发生。
- 历史与状态库结构不变，无需迁移。
