# 06: 统计 `ftpup stats`

**What to build:** 用户按指定天数查看每日传输量、成功/失败/跳过数量，以及合计、日均与峰值日；传输量只统计真正传输的字节。

**Blocked by:** 05（历史查询 `ftpup history`）

**Status:** implemented

- [x] `ftpup stats` 默认 `-days 7`，按 `general.timezone` 的自然日聚合
- [x] 传输量只累计 `ok` + `overwritten` 的 `size`；`skipped_*` 与 `failed` 单列计数
- [x] 每日行输出日期、文件数、传输量、成功、失败、跳过
- [x] 汇总输出合计、日均传输量、峰值日（日期、文件数、传输量）
- [x] `-since` / `-until` 覆盖 `-days`
- [x] `-json` 输出 `days`、`totals`、`average_bytes`、`peak`；`-csv` 可解析
- [x] 窗口内无数据时输出零值汇总而非报错
- [x] 只读打开与缺库行为与 `history` 一致
