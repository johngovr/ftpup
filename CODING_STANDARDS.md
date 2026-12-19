# Coding Standards

供 review agent 使用的**判断类**规则。机械规则（gofmt、go vet、test、零 cgo 三平台
交叉编译、`.scratch` 校验）已由 `make check` 与 CI 强制执行，这里不重复。

- **错误**：用 `fmt.Errorf("...: %w", err)` 包装并保留上下文；不吞错、不返回裸字符串。
- **测试**：只断言**外部行为**（HTTP 契约、控制通道请求/响应、可观察状态），不测内部函数或
  结构；优先复用现有测试骨架（fake client/backend、`httptest`、`uploader.FakeFS`、
  table-driven）。
- **依赖**：只引入纯 Go 依赖；必须保持 `CGO_ENABLED=0` 三平台交叉编译（红线，见 ADR-0004/0005）。
- **域语言**：命名与文档使用 `GLOSSARY.md` 的术语，不漂移到它避免的同义词。
- **决策**：与 `docs/adr/` 冲突时明确指出并重开讨论，不静默覆盖。
- **行为变更**：对外行为变化同步更新 `README.md`、示例配置与相关 AC。
- **注释 / 文档**：中文，解释“为什么”而不是复述代码；不重复单源真源（ADR / spec / 代码）
  已表达的内容。
