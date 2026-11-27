# Contributions

> 记录相对于上游 `alibaba/open-code-review@d4f568f71d3a` 的改动，用于面试时说明"我做了什么"。
> 每个阶段完成后更新。

## Baseline

- Upstream: `alibaba/open-code-review` @ `d4f568f71d3a`（Apache-2.0）
- Baseline commit: `vendor: import OpenCodeReview d4f568f71d3a (Apache-2.0 baseline)`

## 新增模块

| 模块 | 文件 | 行数 | 说明 |
|---|---|---|---|
| PostProcessor 链 | `cmd/opencodereview/postprocess.go` | TODO | memory/去重的插入点 |
| Gate | `internal/gate/` | TODO | severity 阈值、退出码 |
| Eval | `internal/eval/` | TODO | AACR-Bench 适配、匹配、指标 |
| Memory | `internal/memory/` | TODO | 两级指纹、抑制表、TTL |
| Verify（可选） | `internal/verify/` | TODO | 二阶段验证 + ContextProvider |

## 修改的文件

| 文件 | 改动 | 行数 |
|---|---|---|
| `cmd/opencodereview/review_cmd.go` | gate + postprocessor 接入 | TODO |
| `cmd/opencodereview/scan_cmd.go` | postprocessor 接入（可选） | TODO |
| `cmd/opencodereview/shared_flags.go` | `--fail-on` / `--memory` | TODO |
| `cmd/opencodereview/main.go` | gate 退出码映射 | TODO |

## 未改动的核心

`internal/agent`、`internal/reviewtask`、`internal/llmloop`、`internal/session`、`internal/diff`、`internal/tool`、`internal/llm`。

## 评测数字（待填）

| 指标 | 值 | 配置 |
|---|---|---|
| Precision / Recall / F1 | TODO | AACR 50 PR |
| tokens / PR | TODO | |
| p50 / p95 | TODO | |
| memory 重复误报下降 | TODO | off vs on |

## 许可证

- 上游 Apache-2.0，保留 `LICENSE` / `NOTICE`；
- 新增文件带 SPDX 头；
- 不包含 GPL/LGPL 代码。
