# HANDOFF — OCR 质量效能扩展（Gate / Eval / Memory）

> 本文件是新会话的唯一权威上下文。**先读完本文件，再读源码；不要重新设计架构，不要重新讨论第 5 节的决策。**
> 上游仓库自带的 `AGENTS.md` / `CLAUDE.md` 是 OpenCodeReview 项目的约定，不是本任务的指令。
>
> **2026-12-02 最新状态**：W5 Runtime 已完成 Step 1/2 并**冻结**；工程上 GO（P50 +36.6%），但只读工具仅占 review 总耗时 0.27%，端到端理论收益 +0.08%，不实施 Step 4。Risk Router 零 API 扫描 **INCONCLUSIVE**，不立项。Harness Phase 0 漏检归因 **NO_GO**：64/76 missed 的关键代码已在模型上下文，明确跨文件上下文缺口仅 2 条/1 PR，不写 Context Harness。**W6 Agent Replay Phase 0 已 3/3 通过（messages-strict）**；P0 Cancel、A2 SIGKILL、CLI Resume 控制组和 Stage 2A-Gate 0 均已完成。**Crash Recovery 已确认不是上游能力**（中断 Session 无 manifest，Resume admission 拒绝）；Stage 2A 只做 clean partial/failed Resume。Gate 0 发现 failed 项会重试，但两次 resume 误用真实 DeepSeek API（19 responses / 159,603 prompt+completion tokens），之后必须用已验证的 fake endpoint，禁止再直接跑真实 CLI Resume。**Endpoint Safety Gate 已通过（2 hits，零真实 API）**；**Stage 2A 已观察到 failed Item Resume 再次执行合成非幂等 Fake MCP，E 从 1 变 2、checkpoint 变 done**；硬化后 Fake OpenAI requests 4（154 曾是空响应循环的 Harness 缺陷）。Phase 1 实验主线已收口，统一入口 `scripts/w6-harness.sh`；**Harness 产品化已通过 Gate A**（PR #8 与 main push 的 Agent Harness 均成功，artifact PASS：Fake OpenAI 4、Fake MCP 2、real API 0、checkpoint done），**项目主要开发阶段结束**；Capability Model/Phase 2 均未启动。Memory 的 20 PR 正收益已被真负样本 replay 推翻（F1 0.3105→0.2798）；简历不得再写“误报 39→19 / F1 +6.2pp”、Runtime 端到端提速或 Context Harness 正收益。详见 **`HANDOFF-W5-RUNTIME.md`**、`docs/w5-runtime-replay.md`、`docs/w5-risk-router-scan.md`、`docs/w5-harness-phase0.md`、`docs/w6-agent-replay.md`。

---

## 1. 目标与范围

**目标**：在 `alibaba/open-code-review`（简称 OCR）上扩展三块能力，形成一个可量化、可讲清的质量效能项目：

1. **Gate**：`--fail-on <severity>`，按 finding 严重度在 CI 中阻断合并（独立退出码）。
2. **Eval**：AACR-Bench 评测 harness，产出 Precision / Recall / F1、tokens、p50/p95、失败分类。
3. **Memory**：跨 PR 的误报抑制（内容指纹 + TTL + 反馈），度量重复误报下降与真缺陷误伤。
4. **可选 Verify**：对 high/critical findings 做二阶段验证（预算感知上下文 + LLM 判定），用于覆盖 Agent JD 的 loop/context 关键词。

**目标岗位**：质量效能 / AI4SE、Agent 开发；`feedsystem_video_go` 作为第二项目补 Go 后端与 AI 全栈。
**明确缺口**：AI Infra（vLLM / K8s / 推理优化）两个项目都覆盖不了，简历不得宣称。

**非目标（不要做）**：

- 不重写 Agent harness；不新增通用 loop / 多智能体编排 / 插件系统。
- 不做通用 RAG、向量记忆、Web UI。
- 不改核心包：`internal/agent`、`internal/reviewtask`、`internal/llmloop`、`internal/session`、`internal/diff`、`internal/tool`、`internal/llm`。
- 本阶段不碰 feed 项目。

---

## 2. 仓库、版本与许可证

| 项 | 值 |
|---|---|
| 工作副本 | `~/projects/ocr-quality`（上游快照 + 我们的改动） |
| baseline commit | `fa8600a vendor: import OpenCodeReview d4f568f71d3a (Apache-2.0 baseline)` |
| 上游仓库 | `alibaba/open-code-review`，commit `d4f568f71d3a`（2026-11-25） |
| 上游许可证 | Apache-2.0（保留 `LICENSE` / `NOTICE`；新文件加 SPDX 头） |
| Go 版本 | upstream `go.mod` 要求 `go 1.26.10`；本机 1.27.4 兼容 |
| 参考仓库 | `The-PR-Agent/pr-agent` @ `4d993c272850`（MIT，仅架构/指纹参考） |
| 参考仓库 | `SWE-bench/SWE-smith`（MIT，缺陷注入备选） |
| 第二项目 | `feedsystem_video_go` @ `7c1c27d`（public，Go+Gin+GORM+Redis+RabbitMQ+Vue3） |
| 本地参考路径 | `~/projects/refs/{open-code-review,pr-agent,SWE-smith,feedsystem_video_go}` |

**许可证红线**：不拷贝 GPL/LGPL 代码（`golangci-lint` GPL-3.0、`semgrep` LGPL-2.1）；只借鉴行为。可参考 MIT/Apache 的 `reviewdog`、`trivy` 格式，但仍建议自己写（指纹逻辑约 20 行）。

---

## 3. 环境事实

- WSL Ubuntu 24.04，Go 1.27.4，`GOPROXY=https://goproxy.cn,direct`。
- **没有 Docker**（`docker: command not found`）；AACR 数据集/临时 repo 用本地 git 即可，不要依赖容器。
- GPU：RTX 3050 Ti Laptop，**4GB 显存**；vLLM 高并发实验不现实。
- `github.com` DNS 被污染；`codeload.github.com` / `gh-proxy.com` / `gitclone.com` 可用。
- 上游源码是通过 `gh-proxy` 的 tarball 获取的；工作副本没有上游 `.git` 历史，只有我们的 baseline commit。

---

## 4. 源码架构（已核实，带行号）

调用链：

```text
cmd/opencodereview/root.go:15 rootCmd
  └─ review_cmd.go:62 reviewCmd
       └─ :125 executeReviewContext
            ├─ shared.go:111 loadCommonContext / :238 loadLLMRuntime
            ├─ review_cmd.go:251 agent.New(agent.Args)
            ├─ :318 comments = ag.Run(...)            ← memory/gate 的插入点
            ├─ :350 emitRunResult(...)                ← text/json/sarif 输出
            └─ :389 reviewResultError / :424 reviewManifestRequiresNonZeroExit

internal/agent/agent.go:285 Agent.Run
  ├─ :602 loadDiffs
  ├─ selection.go:43 selectFiles
  ├─ grouping.go:30 FileGroup（按规则/文件分组，子 Agent 并发）
  └─ reviewtask/task.go:64 Runner
       └─ llmloop/loop.go:46 Runner / :289 Run
            ├─ llmloop/task.go:39 CompressionPolicy / :44 GracePolicy / :26 ToolExecutor
            ├─ llmloop/compression.go:33 PromptTokenLimit / :71 CountMessagesTokens
            └─ internal/tool/definitions.go:84 Registry；comment_collector.go:14

结果模型：internal/model/review.go:7 LlmComment
  {Path, Content, SuggestionCode, ExistingCode, StartLine, EndLine, Category, Severity}
  Category: bug|security|performance|maintainability|test|style|documentation|other
  Severity: critical|high|medium|low

输出：output.go:303 jsonSummary（tokens/elapsed）/ :360 jsonOutput / :378 outputJSON
      sarif.go:63 sarifResult / :168 severity→SARIF level
状态：session/history.go:42、manifest.go:292、resume.go:20（--resume）
```

模板任务（`internal/config/template/template.go:19-53`）：`MAIN_TASK`、`PLAN_TASK`、`MEMORY_COMPRESSION_TASK`、`RE_LOCATION_TASK`、`REVIEW_FILTER_TASK`、`GROUPING_TASK`、`DEDUP_TASK`、`PROJECT_SUMMARY_TASK`。

**已有能力（不要重做）**：diff 解析、文件选择/分组、LLM 循环、token 预算、上下文压缩、grace round、会话断点、SARIF、规则引擎（`rule_docs/go.md` 已覆盖 Go 错误/nil/并发/channel/timer）、扫描模式。

**真实缺口（只做这三块）**：

| 缺口 | 证据 |
|---|---|
| 按 finding 严重度阻断 | `review_cmd.go:389/:424` 只判定运行失败 |
| 评测 harness | 全仓库无 eval/benchmark 代码；AACR-Bench 仅 README 外链 |
| 跨 PR 误报记忆 | 无 suppression/baseline；只有 gitignore/exclude |

**依赖事实**：`go.mod` 无 qdrant/pgvector/milvus/embedding；工具是 `file_read` / `code_search` / `code_comment` 等词法/文件工具。RAG 不是该架构的一部分。

---

## 5. 已定决策（新会话不得重新讨论，除非有新证据）

| # | 决策 | 理由 |
|---|---|---|
| D1 | 基座用 OCR，不用 pr-agent | Go、Apache-2.0、有 AACR-Bench、与目标栈一致；pr-agent 仅作架构/指纹参考 |
| D2 | 不新造 harness | `agent.Run` + `reviewtask` + `llmloop` 已构成完整 harness |
| D3 | 只做 gate / eval / memory（+ 可选 verify） | 对应真实缺口与 JD |
| D4 | memory 是评论后处理器，不是 loop 改动 | `review_cmd.go:318` 之后过滤，不影响核心 |
| D5 | gate 判定**过滤后**的 comments；退出码 3 | 误报不应阻断 CI；1 保留运行失败 |
| D6 | eval 用子进程调自身 `review --format json` | 装配逻辑在 `cmd`（`shared.go:111/:238`），`internal` 不能反向 import `cmd`；避免重构 |
| D7 | 指纹用 pr-agent 的两级思路，不引入向量库 | `key_issue_fingerprint`（不含行号）抗漂移；`location_fingerprint` 用于 run 内去重 |
| D8 | 不做 RAG；只在可选 verify 里留 `ContextProvider` | 代码审查靠精确检索；避免无收益的向量库 |
| D9 | 核心包零改动；新代码在 `cmd` + `internal/{gate,memory,eval,verify?}` | 降低维护与讲述成本 |
| D10 | 本阶段不碰 feed；AI Infra 缺口明确承认 | 时间/硬件限制；feed 后续补 Go 后端与全栈 |

---

## 6. 预留钩子

### H1（W1 必做）PostProcessor 链

位置：`review_cmd.go:318` 之后、`:350` 之前；`scan_cmd.go:249` 之后（scan 可选）。

```go
// cmd/opencodereview/postprocess.go
type PostProcessor interface {
    Name() string
    Apply(repoDir string, in []model.LlmComment) (out []model.LlmComment, stats Stats)
}
type Stats struct {
    Suppressed int
    Reasons    map[string]int
}
func applyPostProcessors(repoDir string, cs []model.LlmComment, ps []PostProcessor) ([]model.LlmComment, Stats)
```

**不变量**：保持顺序；不修改入参元素；幂等；空输入不 panic；默认空链；stats 进 stderr/JSON 便于审计。
**W1 只注册空链**，W3 再注册 `memory.Filter`。

### H2（W1 必做，文档级）Eval 契约

- 只依赖 `output.go:360 jsonOutput` 的 `comments`、`summary`（tokens/elapsed）、`schema_version`；
- 写入 `docs/eval-contract.md`；后续改动不得破坏这三个字段。

### H3（可选）ContextProvider

仅在做 verify / RAG 消融时需要，新增 `internal/verify`：

```go
type ContextProvider interface {
    Build(ctx context.Context, c model.LlmComment, budgetTokens int) (string, error)
}
// diffContext（默认）/ grepContext / embeddingContext（仅消融）
```

### 已有扩展点（不需要新 hook）

| 能力 | 位置 |
|---|---|
| 工具注册 / MCP | `tool/definitions.go:84`、`internal/mcp` |
| LLM provider | `internal/llm/providers.go`（OpenAI 兼容即可加 DeepSeek） |
| 压缩 / 预算 | `llmloop/compression.go:33/:71`、`reviewtask/task.go:39` |
| 断点续跑 | `session/resume.go:20`、`--resume` |
| 输出 | `output.go`、`sarif.go:63` |

### 不要留的 hook

多智能体编排（已有分组子 Agent）、向量记忆、通用 OutputSink、Programmatic runner 重构、插件系统。

---

## 7. 四周计划（文件级）

### W1 — 基座与 eval 骨架

- [x] `cmd/opencodereview/postprocess.go`：接口 + 空链 + 契约测试。
- [x] `review_cmd.go:318` 与 `scan_cmd.go:249` 接入空链（现有文件约 20 行改动）。
- [x] `docs/eval-contract.md`。
- [x] `internal/eval/dataset.go`：AACR-Bench 适配（先验证 schema）。
- [x] `internal/eval/prepare.go`：临时 repo（git init/fetch/checkout，复用 `internal/gitcmd`）。
- [x] `internal/eval/run.go`：`os.Executable()` + `review --format json --audience agent`。
- [x] 20 PR smoke。

实现记录：AACR 快照是部分 Git 对象库，`fetch` 会因剪枝 tree 失败，`prepare` 自动回退到 `git worktree`；20 PR smoke 使用受控 review stub（本机无 LLM 凭证），当时报告保持 `scored:false`，W2 已开启匹配评分。

验收：`go build ./...`、`go test ./...` 通过；20 条输出合法 metrics JSON；无行为变化（空链）。

### W2 — 指标与 gate

- [x] `internal/eval/match.go`：path 精确 + 行号 `±3` + category 映射 + 贪心一对一。
- [x] `internal/eval/metrics.go` / `report.go`：P/R/F1、分语言/category、tokens、p50/p95。
- [x] `internal/gate/gate.go` + test；`shared_flags.go` / `review_cmd.go` / `main.go` / `gate_error.go`：`--fail-on`、exit 3。
- [x] 50 PR baseline。

实现记录：50 PR harness baseline 使用 oracle stub（本机仍无 LLM 凭证），验证 50/50 检出、匹配、指标与失败分类；`precision/recall/F1` 是 harness 结果，不是模型质量。真实模型 baseline 需要配置 LLM 后重跑。

验收：`--fail-on high` 有 high 时 exit 3、`critical` 时 exit 0；运行失败仍 exit 1；`--preview` 不触发。

### W3 — memory

- [x] `internal/memory/{fingerprint,store,filter}.go` + tests：两级指纹、JSON 存储、TTL、过期。
- [x] `cmd/opencodereview/memory_cmd.go`：add/list/remove（或 `suppress` 子命令）。
- [x] 注册为 PostProcessor；`--memory off|on` 默认 off。
- [x] eval 子进程传 `--memory`；对比 off/on。

实现记录：PostProcessor 契约下沉到 `internal/postprocess`（internal 包不能 import main）；eval 的 `--memory on --memory-store <file>` 把 curated store 安装进每个临时检出（检出是 scratch 树，不装就无法跨 run 生效）。

**真实 A/B 结果（2026-11-29，DeepSeek Flash，20 条，AACR v2，temperature=0，单变量）**：
- 早期 A/B（默认温度）被生成方差污染：content 指纹跨 run 复发 0%，matched 波动全来自方差——已归档 `eval-results/w3-ablation-paired.json`；
- 根因验证：prompt 注入分钟级时间戳 → 结构性非确定；实测 temp=0 下重跑同 PR 评论逐字复发仍为 0%，但**位置指纹（path+行号±3+category）复发 59–65%**；
- 据此升级双通道抑制（content + location，commit d827d8b）后重跑干净消融：**P 0.306→0.508、FP 失败 39→19（−51%）、mislocated −70%、wrong_category −67%、F1 0.308→0.370；代价 recall −0.018（matched 34→32）**；实际抑制 51 条（content 0 命中 + location 51——双通道设计由数据驱动验证）；
- coverage 两臂完全一致（0.8090，temp=0 复现了运营路径）；数据归档 `eval-results/w3-ablation-final.json`。

**方向校准（来自上游官方路线）**：上游已有“反思模型作为过滤器”的单次误报过滤，以及“三层递进定位”；W3 不重复这两件事，定位为**特定领域（repo/language/rule/category）的跨 PR 长期误报记忆**：
- L1 `location_fingerprint`：path + line + category，仅用于本次 run 内去重；
- L2 `key_issue_fingerprint`：content/category 归一化、不含行号，抗 comment 漂移；
- store：JSON + TTL + feedback，按 repo/language/rule 分域；
- 指标：重复误报拦截率、真缺陷误伤率、recall 变化；不以“总误报拦截率”冒充上游反思过滤的成绩。

验收：抑制后输出缺失对应 comment；真缺陷误伤需人工核验；测试覆盖指纹稳定性/过期/空存储。

### W4 — 消融与材料

- [x] 20 条全量消融：effort low/medium/high、`--no-filter`、memory on/off（temperature=0，报告 `docs/w4-ablation-report.md` + `eval-results/w4-ablation-matrix.json`）。
- [x] 失败分类：漏报（定位错/类别错/误报/预算/不可评审）。
- [x] `CONTRIBUTIONS.md`（新增包/改动文件/真实数字）、简历 bullet 已填充真实数字。
- [x] 可选：verify pass + ContextProvider。
- [ ] 200 PR（或 100）全量扩展（快照已备 24 仓库，待预算）。
- [x] `README` 增补（Quality-Engineering Extension 章节 + 消融表 + 复现命令）。

实现记录（2026-11-29）：`internal/verify` — Verifier 作为 PostProcessor，对 ≥high 的 finding 做预算内 judge 复核（FileContextProvider 提供 ±40 行窗口，路径穿越拒绝），withdraw 撤销 / 错误与预算耗尽保留并分 reason 计数；`review --verify on|off` + `--verify-budget`（默认 5 万 token）。e2e：fixture judge withdraw → 评论在输出前消失、gate 通过；uphold → 保留；off → 不变。

**效果已实测（离线回放，2026-11-29）**：新增 `ocr eval verify <report>`，冻结基线臂已归档的 predictions，只重跑 judge（不重跑 review）。111 条预测中 31 条 high/critical 进入复核；两次回放分别撤回 1 条（TP 丢失 0、FP 移除 1，F1 +0.003）和 0 条（指标不变），judge token 为 review 总量的 1.4–1.8%。结论：高危段误报密度低，verify 收益在 judge 抖动内，**默认关闭**；误报主体在 medium/low，需先加 `--verify-min-severity` 才能测。证据：`eval-results/abl-temp0-off.verified.json`、`eval-results/w4-verify-replay.json`、报告 §4。

**运行时尝试（负结果，已回滚，2026-12-01）**：先做 `ocr eval trace` 诊断（20 PR：7 partial、17 个未覆盖文件 100% 是 budget、工具失败仅 3/664），据此实现 `--budget-scheduler`（请求级 reserve/settle + per-group lease）。20 PR 对照结果：coverage 0.809→0.472、F1 0.308→0.218、tokens −24%、2 个运行完全失败；把预算提高到 baseline 实际花费（cline pr5524 55 万）仍是 0/18（baseline 53.6 万覆盖 14/18）。根因是请求级预留在并发 group 之间形成 finalization 活锁；baseline 的"超支"实际在买 coverage。调度代码已回滚，`ocr eval trace` 与诊断证据保留；运行时线停止，不再投入。

---

## 8. 评测协议（AACR-Bench）

- 数据集：50 仓库 / 200 PR / 10 语言 / 1,505 条标注（HuggingFace `Alibaba-Aone/aacr-bench`；国内用 `hf-mirror.com`）。
- 匹配：同 `Path`；`StartLine` 落在 `[Start, End] ± 3`；category 做映射；一条预测只匹配一条真值，按距离贪心。
- 指标：Precision、Recall、F1、分语言/category、`summary.total_tokens`、`summary.elapsed`、$/PR。
- 基线：默认配置 vs effort 三档 vs `--no-filter`；memory off/on。
- 报告必须写：模型、effort、并发、数据集子集、失败分类、局限（OCR 召回是设计取舍）。

---

## 9. 简历定位（同一套项目）

- **质量效能 / AI4SE**：gate + eval + memory；写 P/R/F1、$/PR、重复误报下降。
- **Agent 开发**：复用并扩展 plan→tool loop→compression→filter；写 memory/context/eval；如实说明 loop 为复用。
- **Go 后端**：feed 为主（MySQL/Redis/MQ/并发/幂等），OCR 的 Go/CI 为辅。
- **AI 全栈**：feed 的 Vue3 + SSE + 新增 AI assistant 流式接口（后续）。
- **AI Infra**：**不要宣称** vLLM/K8s/推理优化；硬件与项目均不覆盖。

---

## 10. 新会话第一步命令

```bash
cd ~/projects/ocr-quality
git log --oneline -2
go build ./cmd/opencodereview
go test ./... 2>&1 | tail -5
grep -n "func executeReviewContext" cmd/opencodereview/review_cmd.go
grep -n "comments, runErr = ag.Run" cmd/opencodereview/review_cmd.go
```

行号会随改动漂移；**优先按符号名定位**（函数/类型），不要死认行号。

---

## 11. 未决问题

1. 是否锁上游 release tag（当前用 commit `d4f568f71d3a`）？
2. AACR-Bench 的下载镜像与数据集许可证（使用前确认）。
3. 是否做可选 verify pass（会影响 W4 工期）。
4. 是否公开发布 fork（Apache-2.0 合规 + `CONTRIBUTIONS.md`）。
5. LLM provider/模型与预算上限（DeepSeek 优先，`--max-tokens-budget`）。

---

## 12. 防信息丢失规则

- 本文件是权威上下文；第 5 节决策为最终决定，除非有**新证据**（源码/数据）推翻。
- 参考仓库在 `~/projects/refs/`，不需要再联网搜索架构。
- 任何新设计必须引用一个现有类型/函数（文件:符号），否则先质疑是否必要。
- 每完成一个阶段，更新本文件的复选框与"已定决策"（如有变化）。
