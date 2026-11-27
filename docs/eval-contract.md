# 评测契约（v1）

本文件锁定 eval harness 与 OCR 输出之间的最小依赖。**任何改动不得破坏以下字段。**

## 输入：`ocr review --format json --audience agent`

只依赖 `cmd/opencodereview/output.go:360 jsonOutput` 中的：

| 字段 | 用途 | 备注 |
|---|---|---|
| `schema_version` | 契约版本 | 缺失时按 v1 处理 |
| `comments[]` | 预测结果 | 元素为 `internal/model/review.go:7 LlmComment` |
| `comments[].path` | 匹配文件 | 与 ground truth 精确比较 |
| `comments[].start_line` / `end_line` | 匹配行号 | 允许 ±3 行 |
| `comments[].category` | 类别映射 | bug/security/performance/maintainability/test/style/documentation/other |
| `comments[].severity` | 分档统计 | critical/high/medium/low |
| `comments[].content` / `suggestion_code` / `existing_code` | 可执行性/指纹 | memory 指纹使用 |
| `summary.total_tokens` / `input_tokens` / `output_tokens` | 成本 | 见 `output.go:303` |
| `summary.elapsed` | 延迟 | 字符串，需解析 |

## 输出（eval 自产）

```json
{
  "schema": "ocr.eval/v1",
  "dataset": {"name": "aacr-bench", "subset": 50, "frozen_at": "..."},
  "config": {"model": "...", "effort": "...", "memory": "off", "filter": true},
  "metrics": {
    "precision": 0.0, "recall": 0.0, "f1": 0.0,
    "by_language": {}, "by_category": {},
    "tokens_per_pr": 0, "p50_seconds": 0, "p95_seconds": 0,
    "cost_per_pr_usd": 0.0
  },
  "failures": {"mislocated": 0, "wrong_category": 0, "missed": 0, "false_positive": 0}
}
```

## 稳定性规则

1. 字段只增不改；新增字段必须 optional。
2. `comments` 的顺序不作为语义（匹配前排序）。
3. 行号可能因 diff 变化漂移，匹配允许 ±3；不放宽路径。
4. `--preview` 不产出 comments，不进入 eval。
5. memory 过滤只减少 `comments`，不改变元素结构；eval 必须记录 `memory: off|on`。
