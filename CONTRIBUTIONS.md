# Contributions

> 记录相对于上游 `alibaba/open-code-review@d4f568f71d3a` 的改动，用于面试时说明"我做了什么"。
> 每个阶段完成后更新。

## Baseline

- Upstream: `alibaba/open-code-review` @ `d4f568f71d3a`（Apache-2.0）
- Baseline commit: `vendor: import OpenCodeReview d4f568f71d3a (Apache-2.0 baseline)`

## 新增模块

| 模块 | 文件 | 行数 | 说明 |
|---|---|---|---|
| PostProcessor 链 | `internal/postprocess/` + `cmd/opencodereview/postprocess.go` | 107 | 接口下沉 + 顺序/不变量/幂等契约测试（310 行测试） |
| Eval | `internal/eval/{dataset,prepare,run,match,metrics,rescore,negatives,verify_replay}.go` | 2,098 | AACR 适配、临时检出、runner、匹配、指标、离线重算、负样本、verify 回放（1,511 行测试） |
| Eval CLI | `cmd/opencodereview/eval_cmd.go` | 674 | `ocr eval` / `eval rescore` / `eval instances` / `eval verify` 命令（190 行测试） |
| Gate | `internal/gate/` | 138 | severity 阈值、`gate.Error`、exit 3（112 行测试） |
| Gate CLI | `cmd/opencodereview/gate_error.go` | 38 | 退出码映射、过滤后判定（128 行测试） |
| Memory | `internal/memory/` | 488 | 内容+位置双通道指纹、抑制表、TTL、store（537 行测试）；实验性，最终收益不成立，见更正 |
| Memory CLI | `cmd/opencodereview/memory_cmd.go` | 235 | `ocr memory add/list/remove`（e2e 123 行） |
| Verify（可选） | `internal/verify/` | 227 | 二阶段验证 + ContextProvider + 预算控制（234 行测试）；默认关闭，未作为最终主成果 |
| Agent replay | `internal/agentreplay/` | — | Messages-strict Trace Replay、E/M/W/R/C 状态探针、P0/A2/Stage 2A 回归 |
| Tool replay | `internal/eval/toolreplay_*.go` | — | 只读工具批次离线回放、串并行对比、envelope/R 报告 |
| Harness / CI | `scripts/w6-harness.sh`、`.github/workflows/harness.yml` | — | 统一 Runner、Fake OpenAI/MCP、Endpoint Safety、GitHub Actions artifact |

W1 smoke：20 个 AACR v2 PR 走通 `snapshot -> 临时 git 检出 -> review 子进程 -> metrics JSON`。W2 的 50 PR harness baseline 使用 oracle stub（本机没有 LLM 凭证），验证 50/50 检出、匹配、分类与指标；这些数字不是模型质量，真实模型基线需要配置 LLM 后重跑。

## 修改的文件

| 文件 | 改动 | 行数 |
|---|---|---|
| `cmd/opencodereview/review_cmd.go` | postprocessor 空链 + gate 最终判定 + 示例 | +8 |
| `cmd/opencodereview/scan_cmd.go` | postprocessor 空链接入 | +3 |
| `cmd/opencodereview/shared_flags.go` | `--fail-on` 注册与校验 | +6 |
| `cmd/opencodereview/main.go` | gate 退出码映射 | +2/-1 |
| `cmd/opencodereview/retry_fake_llm_test.go` | gate fixture（test-only） | +17 |
| `docs/eval-contract.md` | 契约、匹配口径、gate 契约 | +63 |
| `.gitignore` | 忽略 smoke 产物 | +3 |

## 未改动的核心

`internal/agent`、`internal/llmloop`、`internal/diff`、`internal/llm` 的 Agent Loop/Dispatcher 未重构；`internal/session/history.go`、`internal/reviewtask/tools.go`、`internal/tool/definitions.go` 仅有工具耗时遥测与只读 Provider 注册的小改动。

## 评测数字（更正）

> **更正（2026-12）**：旧的 memory `39 → 19` / `F1 +0.062` 不再是有效质量结论。原 seed 把所有未匹配预测当作负样本；真负样本 replay（56 条专家驳回，14/20 PR）使 F1 从 **0.3105** 降到 **0.2798**，表观增益消失。旧数字只保留在历史实验记录中，不应在简历、README 或面试中作为收益引用。详见 `HANDOFF-W5-RUNTIME.md`。

最终 Harness 证据：

- **Evaluation**：AACR-Bench 子集 20 PR / 6 仓库 / 110 条专家评论；评论匹配、P/R/F1、失败归因、离线重算。
- **Trace Replay**：3/3 选取真实 Group；37 次请求消息逐字节匹配；comments 与 tool results 语义一致。
- **Tool Replay**：245/245 纯只读批次、506/506 调用；623/623 只读调用；串行 vs 2 路 P50 −36.56%，P90 ratio 0.9304，累计 −31.91%。
- **价值判断**：只读工具关键路径占 review 总耗时 0.27%，端到端理论上限 +0.08%；未推进生产 Runtime 并行化。
- **Harness CI**：PR #8 与 main push 在 GitHub-hosted Runner 通过；artifact 记录 Fake OpenAI 4、Fake MCP 2、real API 0、resume checkpoint done。
- **边界**：无 Sandbox/permission/HITL、无 crash recovery、无 Tool Journal/exactly-once；这些不是本项目已交付能力。

## 许可证

- 上游 Apache-2.0，保留 `LICENSE` / `NOTICE`；
- 新增文件带 SPDX 头；
- 不包含 GPL/LGPL 代码。
