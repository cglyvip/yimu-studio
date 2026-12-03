# 项目开发工作流程

本页把喵剧 AI 的日常开发、验证与交付步骤整理成可执行清单。仓库级硬约束以 [CLAUDE.md](../CLAUDE.md)、[贡献指南](../CONTRIBUTING.md)、[开发指南](development.md) 和 [发版检查清单](release-checklist.md) 为准；规则冲突时先遵守更严格的仓库政策。

## 1. 接手任务

1. 从 `main` 更新代码；确认工作区干净、当前分支和远端状态。
2. 一件事一个分支 / PR，分支名如 `fix/history-export`、`feat/model-config`。
3. Bug 先补一个能复现问题的失败测试，再修实现；新功能先明确用户场景、验收标准、可改路径和禁止操作。
4. 先读相邻代码、相关测试、调用方和配置/迁移逻辑；不要重复造已有能力。
5. 不确定产品行为或涉及破坏性数据迁移时，先停下来澄清并设计兼容路径。

## 2. 实现与数据安全

- 跟随周围代码风格，注释以中文为主；小步提交，避免把无关格式化混入功能 PR。
- 数据库改动配迁移与回归测试；升级必须考虑旧数据、重启幂等性和失败回滚。
- API Key、令牌、个人数据不得进入源码、测试快照、日志或提交；不要读取/修改 `.env` 或密钥文件。
- 不把日常使用的数据目录用于验证；只用临时隔离数据。不要触发会计费且不可取消的生成任务。
- 不弱化 sidecar 的 localhost、Origin、Host、令牌检查。
- 不改 `cli/skill/`、`seed/skills.jsonl` 等官方 Skill 数据，除非另立任务并获仓库负责人批准。

## 3. 按改动路径验证

在受影响子项目目录执行对应命令；先格式化，再测。只报告实际执行并通过的检查。

| 改动 | 检查 |
|---|---|
| `server/` | `gofmt -l .`、`go vet ./...`、`go test -race ./...` |
| `cli/` | `gofmt -l .`、`go vet ./...`、`go test -race ./...` |
| `web/` | `pnpm install --frozen-lockfile`（依赖变动时）、`npx tsc --noEmit`、`npx vitest run`、`npx vite build` |
| `src-tauri/` | `cargo test --locked` |
| `scripts/` | `bash scripts/version.sh check`、`node --test scripts/lib/*.test.mjs` |
| 多层改动 | 分别运行所有受影响路径的检查；对启动/迁移改动再跑临时数据目录的集成验证 |

涉及 UI 的任务要实际操作验证。Ratchet 任务按 `.claude/skills/verify-tvmao/SKILL.md`：临时验证实例、CLI/浏览器驱动、至少三类证据；只做不计费的冒烟，不点击生成。

## 4. 评审前自查

- [ ] 只包含一个清楚的用户目标；没有密钥、临时文件、个人数据或无关改动。
- [ ] 新增/修改测试覆盖正常路径、失败路径、权限边界和升级/重启场景（按适用情况）。
- [ ] 对照 `git diff` 检查数据兼容、安全性、错误处理、事务与并发行为。
- [ ] 记录执行过的命令及真实结果；没跑的检查明确写“未运行”，CI 未完成写“CI 待核”。
- [ ] 更新必要的用户文档、开发文档和迁移说明。

## 5. 提交与 GitHub 交付

1. 提交信息格式：`<类型>(<范围>): <说明>`，例如 `fix(history): 修复批量导出`、`feat(settings): 支持自定义模型`。
2. 推送功能分支并创建 **ready** Pull Request（不建 draft），说明改了什么、为什么、如何验证，并关联 Issue（如有）。
3. PR 必须通过 CI，分支与 `main` 同步；安排一位非作者且模型家族不同的 verifier 在当前 head 审查。
4. Agent 不合并、不推送 `main`、不 force push；只有负责人按仓库批准流程完成合并。收到 review 后按意见修复并重跑受影响检查。
5. 交接给其他电脑/开发者时，确保功能分支已推送，写清分支名、最新提交、剩余事项、验证状态和风险；不要只依赖本地未提交改动。

## 6. Ratchet 任务附加流程

本仓库的协调者只改 `.ratchet/`，worker 按 kickoff 任务书限定可写路径；任务书由 `ratchet.py precheck-brief` 检查，回报用 `ratchet.py check-report`。按任务关卡和批准文件执行。禁止运行 `miaoju run <节点ID>`、`miaoju node run` 或直接调用 sidecar 生成写接口；这些操作会计费且不可取消。只读的 `miaoju run get`、`miaoju run wait` 可以使用。
