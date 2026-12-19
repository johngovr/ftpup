## Agent skills

### Issue tracker

Issues and specs are tracked as local markdown files under `.scratch/`. See `docs/agents/issue-tracker.md`.

### Triage labels

The five canonical triage labels: `needs-triage`, `needs-info`, `ready-for-agent`, `ready-for-human`, `wontfix`. See `docs/agents/triage-labels.md`.

### Domain docs

Single-context: `GLOSSARY.md` plus `docs/adr/` at the repo root. See `docs/agents/domain.md`.


### 中文输出

使用简体中文交流时，表达应自然、直接。普通叙述使用完整中文；专用概念首次出现时可附英文，后文沿用一致的中文称呼。产品名、命令、代码标识符和配置值保持原样。提问、任务和状态汇报应清楚说明实际行动与结果，不逐字直译英文，不堆砌术语。涉及状态、条件和操作时，保持含义准确。

## 具体执行规则

1. 无明确指令前，无论是build 还是 plan 模式 不准编码； 
2. 提交前运行 `make check`（gofmt / vet / test / 零 cgo 三平台交叉编译 / `.scratch` 校验）；
   review 判断标准见 `CODING_STANDARDS.md`。
