# Contributions

> 记录相对于上游 `alibaba/open-code-review@d4f568f71d3a` 的改动，用于面试时说明"我做了什么"。
> 每个阶段完成后更新。

## Baseline

- Upstream: `alibaba/open-code-review` @ `d4f568f71d3a`（Apache-2.0）
- Baseline commit: `vendor: import OpenCodeReview d4f568f71d3a (Apache-2.0 baseline)`

## 新增模块

| 模块 | 文件 | 行数 | 说明 |
|---|---|---|---|
| PostProcessor 链 | `cmd/opencodereview/postprocess.go` | 84 | 空链 + 顺序/不变量/幂等契约测试（228 行测试） |
| Eval | `internal/eval/{dataset,prepare,run,match,metrics}.go` | 1,509 | AACR 适配、临时检出、runner、匹配与指标（985 行测试） |
| Eval CLI | `cmd/opencodereview/eval_cmd.go` | 328 | `ocr eval` 命令、报告写出（179 行测试） |
| Gate | `internal/gate/` | 138 | severity 阈值、`gate.Error`、exit 3（112 行测试） |
| Gate CLI | `cmd/opencodereview/gate_error.go` | 38 | 退出码映射、过滤后判定（128 行测试） |
| Memory | `internal/memory/` | TODO | 两级指纹、抑制表、TTL（W3） |
| Verify（可选） | `internal/verify/` | TODO | 二阶段验证 + ContextProvider（W4） |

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

`internal/agent`、`internal/reviewtask`、`internal/llmloop`、`internal/session`、`internal/diff`、`internal/tool`、`internal/llm`。

## 评测数字

| 指标 | 值 | 配置 |
|---|---|---|
| Harness 自检 P/R/F1 | 0.8698 / 1.0000 / 0.9304 | AACR v2 50 PR，oracle stub，**非模型质量** |
| Harness 自检 tokens / PR | 1200.2 | 同上 |
| Harness 自检 p50 / p95 | 1s / 1s | 同上 |
| 真实模型 Precision / Recall / F1 | TODO | 需配置 LLM 凭证后重跑 |
| memory 重复误报下降 | TODO | off vs on（W3） |

50 PR 自检的失败分类为 `false_positive=50, missed=0, mislocated=0, wrong_category=0`，与 oracle stub 每个 PR 额外注入 1 条噪声的预期一致。报告：`eval-results/w2-50pr-baseline.json`（gitignored）。

## 许可证

- 上游 Apache-2.0，保留 `LICENSE` / `NOTICE`；
- 新增文件带 SPDX 头；
- 不包含 GPL/LGPL 代码。
