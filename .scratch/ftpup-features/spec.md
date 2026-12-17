# ftpup 监控与上传能力增强 spec

Status: implemented

## 背景

针对以下六个问题重新审计现有实现并规划落地方案：

1. 默认监控目录是哪些？
2. FTP 服务器使用非默认端口时如何处理？
3. 如何判定一个文件写入完成、可以被上传？
4. 是否支持同时监控多个目录？
5. 如何支持不同类型的文件？
6. 如何判断一个文件上传成功？

## 审计结论

| # | 问题 | 结论 | 本次动作 |
|---|---|---|---|
| 1 | 默认监控目录 | 无默认，`watch.dir` 必填 | 保持不变；新增 `watch.dirs` 作为多根入口 |
| 2 | 非默认 FTP 端口 | 已支持；`port=0` 按协议推断 21/21/990/22，非 0 直接使用 | 无代码改动 |
| 3 | 写入完成判定 | size+mtime 连续 `stability_seconds` 不变 | 新增 `min_age_seconds` 下限 |
| 4 | 多目录 | 仅支持单根 | 新增 `watch.dirs`，优先于 `watch.dir`，无效项回退 |
| 5 | 不同文件类型 | 无类型过滤，所有普通文件上传 | 新增 `include_extensions` 白名单 |
| 6 | 上传成功判定 | 原子上传 + 远程 size 校验 + 重试 | 新增 `verify_retries` 校验重试 |

## 配置

```toml
[watch]
dir                 = "D:/data/inbox"          # 单根简写
# dirs              = ["D:/inbox", "E:/backup"] # 多根；优先于 dir，无效项跳过
include_extensions  = [".csv", ".xml"]          # 空 = 不过滤
min_age_seconds     = 0                         # 0 = 仅稳定性窗口

[remote]
verify_retries      = 0                         # size 校验失败后的额外重试
```

归一化规则：`config.Load` 只做语法归一化（`dir`/`dirs` 转绝对路径、过滤空串、去重）；启动或 `validate` 时由 `ResolveWatchRoots` 检查文件系统，`dirs` 优先、无效项跳过、全部无效时回退 `dir`，两者都无有效项则报错；`include_extensions` 转小写、补前导点、去重；失败目录默认取第一个**有效**根的兄弟目录 `ftpup-failed`。

## 行为

- 扫描遍历所有根；fsnotify 为每个根注册监听，轮询仍是事实来源。
- 文件成为 eligible 需同时满足：size/mtime 稳定满 `stability_seconds`、mtime 年龄 ≥ `min_age_seconds`、扩展名命中白名单（若非空）、非零字节（若启用）、不命中忽略规则。
- `preserve_relative_path` 同时决定上传与失败归档的子目录层级：开启时都以命中的根为基准
  保留相对子路径，关闭时都按文件名平铺；文件不在任何根内时回退文件名。
- 上传后校验远程 size；`verify_retries > 0` 时按 0.5s 线性退避重试，仍不匹配则记为失败并按既有重试/失败目录流程处理。

## 验收

- `internal/config`：多根归一化、`dirs` 优先与无效回退、扩展名归一化、`min_age`/`verify_retries` 校验、配置路径发现、`validate` 退出码。
- `internal/scanner`：多根扫描、扩展名过滤、`min_age` 门槛。
- `internal/app`：多根相对路径、跨两个目录的端到端上传。
- `internal/uploader`：`verifyRemote` 重试成功/耗尽/跳过未知 size/上下文取消。

## 已知限制

- 类型过滤仅按扩展名，不做 MIME/内容嗅探。
- 完整性仍基于 size+mtime，未引入文件锁。
- 校验仅比较 size，不做内容哈希。
- 仍只有一个生效远程目标。
