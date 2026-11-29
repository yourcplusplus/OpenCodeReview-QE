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

**真实模型基线（DeepSeek Flash，AACR v2 20 PR，temperature=0，单变量消融）**

| 指标 | memory off | memory on | Δ |
|---|---:|---:|---:|
| Precision | 0.3063 | **0.5079** | +0.20 |
| Recall | 0.3091 | 0.2909 | −0.018（真缺陷代价） |
| **F1** | 0.3077 | **0.3699** | +0.062 |
| 误报失败 | 39 | **19** | −51% |
| 定位失败 | 23 | **7** | −70% |
| 类别失败 | 15 | **5** | −67% |
| 覆盖率 | 0.809 | 0.809 | 不变 |
| tokens/PR | 40.0 万 | 41.0 万 | +2% |

memory 实际抑制 51 条生成评论（占生成量 45%），通道归因：content 0 命中、**location 51 命中**——实测内容指纹跨 run 复发 0%（prompt 注入时间戳导致结构性非确定），位置指纹复发 59–65%，双通道由数据驱动得出。误伤上界 5 条 / 净 2 条（temp=0 仍保留时间戳方差，报告归档 `eval-results/w3-ablation-final.json`）。

**effort 消融**：low 省 28% token 掉 0.047 F1；**high 多花 10% token 只涨 0.005 F1**——曲线在 medium 饱和。
**filter 消融**：本子集端到端未测出净收益（F1 +0.024 在方差内，误报数不变）；与官方拦截率口径不矛盾。
**Harness 自检（oracle stub，非模型质量）**：50 PR oracle 基线 P/R/F1 = 0.8698/1.0000/0.9304，失败分类与注入噪声一致，证明打分器正确。
完整报告：`docs/w4-ablation-report.md` + `eval-results/w4-ablation-matrix.json`。

## 许可证

- 上游 Apache-2.0，保留 `LICENSE` / `NOTICE`；
- 新增文件带 SPDX 头；
- 不包含 GPL/LGPL 代码。
