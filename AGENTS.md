## Agent skills

### Issue tracker

Issues and specs are tracked as local markdown files under `.scratch/`. See `docs/agents/issue-tracker.md`.

### Triage labels

The five canonical triage labels: `needs-triage`, `needs-info`, `ready-for-agent`, `ready-for-human`, `wontfix`. See `docs/agents/triage-labels.md`.

### Domain docs

Single-context: `GLOSSARY.md` plus `docs/adr/` at the repo root. See `docs/agents/domain.md`.

## 具体执行规则

1. 无明确指令前，无论是build 还是 plan 模式 不准编码； 
2. 提交前运行 `make check`（gofmt / vet / test / 零 cgo 三平台交叉编译 / `.scratch` 校验）；
   review 判断标准见 `CODING_STANDARDS.md`。
