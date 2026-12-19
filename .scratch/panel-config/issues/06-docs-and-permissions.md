# 06: 收尾：文档与权限边界

**What to build:** 收口文档与边界：更新 README / 示例配置 / AC；验证 `/etc/ftpup` 等属 root 或服务账户时面板以桌面用户保存的失败与置灰行为；给出配置编辑手工冒烟清单。

**Blocked by:** 05 生效与重启 UX

**Status:** ready-for-agent

- [ ] README「配置」「已知限制」更新：面板可编辑配置、配置级 `reload`、口令仍只读
- [ ] 示例配置与帮助文本与新 schema 一致
- [ ] 权限边界验证：`/etc/ftpup` 等 root / 服务账户所属文件的保存失败与置灰行为
- [ ] 新增配置编辑手工冒烟清单（查看 / 编辑 / 保存 / reload / 重启）
- [ ] 验收对照（AC）表更新
- [ ] `go test ./...`、`go vet ./...`、三平台 `CGO_ENABLED=0` 构建全绿
