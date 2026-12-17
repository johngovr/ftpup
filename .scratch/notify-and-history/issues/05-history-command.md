# 05: 历史查询 `ftpup history`

**What to build:** 用户可按文件名模糊检索上传历史，按时间与状态过滤，查看完成时间、文件名、大小、状态、耗时、远程路径与错误；可输出 JSON/CSV；daemon 运行时可安全查询；库缺失或无记录时给出明确结果。

**Blocked by:** None（can start immediately）

**Status:** implemented

- [x] `ftpup history` 以只读方式打开 state database，不建表、不迁移、不写库
- [x] `-file` 对 `file_name` 做大小写不敏感子串匹配
- [x] `-days N`（含今天）、`-since` / `-until`、`-status`（可重复）、`-limit`（默认 20，0 = 不限）均生效
- [x] `-since` / `-until` 与 `-days` 同时给出时以显式区间为准
- [x] 默认按 `finished_at` 倒序；表格列为完成时间、文件名、大小、状态、耗时、远程路径、错误（空值显示 `-`）
- [x] `-json` 与 `-csv` 输出字段完整、可被脚本解析
- [x] `-db` 覆盖 `general.state_db`；相对路径相对进程工作目录解析
- [x] 库文件不存在时退出码 2 并打印解析到的路径与来源
- [x] 库存在但无匹配时退出码 0 并输出“无记录”
- [x] daemon 同时写入时查询不被阻塞、不报 busy
