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
    "predictions": 0, "references": 0, "matched": 0,
    "by_language": {}, "by_category": {},
    "coverage": 0.0, "unreviewable_references": 0,
    "line_distance": {"exact": 0, "within_3": 0},
    "tokens_per_pr": 0, "p50_seconds": 0, "p95_seconds": 0,
    "cost_per_pr_usd": 0.0, "scored": false
  },
  "failures": {"mislocated": 0, "wrong_category": 0, "missed": 0, "false_positive": 0, "unreviewable": 0}
}
```

## 稳定性规则

1. 字段只增不改；新增字段必须 optional。
2. `comments` 的顺序不作为语义（匹配前排序）。
3. 行号可能因 diff 变化漂移，匹配允许 ±3；不放宽路径。
4. `--preview` 不产出 comments，不进入 eval。
5. memory 过滤只减少 `comments`，不改变元素结构；eval 必须记录 `memory: off|on`。

## 实现状态（W1/W2）

W1 负责把数据、检出、子进程和报告形状跑通：

- `internal/eval/dataset.go`：读取 AACR-Bench v1/v2 的 JSON array 或 JSONL，按 PR 聚合；
- `internal/eval/prepare.go`：解压 `owner__repo.tar.gz`，优先 `git init/fetch/checkout`；AACR 快照是部分对象库，fetch 碰到剪枝 tree 时回退到 `git worktree add`；
- `internal/eval/run.go`：`os.Executable()`（或 `--review-bin`）+ `review --format json --audience agent`，解析并汇总 tokens/elapsed；
- `cmd/opencodereview/eval_cmd.go`：`ocr eval` 子命令。

W2 在 W1 之上计算分数：

- `internal/eval/match.go`：path 精确、`StartLine ∈ [Start, End] ± 3`、category 归一后比较、按行距贪心一对一；
- `internal/eval/metrics.go`：总体与分 language/category 的 Precision/Recall/F1、失败分类；
- 匹配器执行后 `"scored": true`；只有数据集缺失或没有可匹配实例时才为 false。`runs[]` 是 optional 审计数组，记录每个 PR 的 status、退出码、comments、tokens 和错误。

### 指标口径

- `precision = matched / predictions`，`recall = matched / references`，`f1 = 2PR/(P+R)`；
- 一条预测最多匹配一条参考，一条参考最多匹配一条预测；候选按行距、预测序号、参考序号稳定排序后贪心；
- category 归一：`Code Defect → bug`，`Security Vulnerability → security`，`Performance → performance`，`Maintainability and Readability / style / test / documentation / other → maintainability`；
- `by_language` / `by_category` 的 value 是 `{precision, recall, f1, predictions, references, matched}`；
- 失败分类：`missed` 是未匹配参考数；未匹配预测在同 path、行号命中但 category 不同时记 `wrong_category`，同 path/category 但行号超出时记 `mislocated`，其余记 `false_positive`；
- `coverage`：子进程 manifest 的 completed/selected 聚合，"文件没被审到"是运营缺口，不算模型漏报；
- `unreviewable_references` / `failures.unreviewable`：落在被排除文件（lockfile、不支持后缀、secret 路径）上的参考数，永远不可能匹配，单列出来避免 recall 被系统性压低；
- `line_distance`：命中对里预测起点到参考区间的距离分布，exact（0）vs within ±3，直接回答上游指出的"位置漂移"问题。

### AACR 映射

| AACR 字段 | eval 字段 | 规则 |
|---|---|---|
| `pr_url` | `Instance.Repo` / `PRNumber` | 解析 `github.com/<owner>/<repo>/pull/<n>` |
| `pr_source_commit` | `BaseCommit` | 原样使用 |
| `pr_target_commit` | `HeadCommit` | 原样使用 |
| `from_line` / `to_line` | `StartLine` / `EndLine` | 归一成闭区间；任一端缺失用另一端补齐 |
| `note` | `ReferenceComment.Content` | 空文本拒绝 |
| `label` | 过滤条件 | 默认只保留 `1`；`--all-labels` 才包含 `0` |

instance id 使用 `owner__repo-pr<number>@<target前7位>`，带上 PR 号是为了避免 AACR 中多个 PR 共享 target commit 时冲突。默认快照名为 `owner__repo.tar.gz`。

### 运行

```bash
ocr eval --dataset data/v2/dataset.json --limit 20 \
  --repo astral-sh/uv --repo sveltejs/svelte \
  --snapshot-dir ~/.cache/opencodereview/eval/snapshots \
  --repo-cache ~/.cache/opencodereview/eval/repos \
  --output metrics.json
```

`--snapshot-dir` 放 HuggingFace `Alibaba-Aone/aacr-bench-repos` 的 `repos/*.tar.gz`。没有 LLM 凭证时可以用 `--review-bin` 指向一个受控 stub 做 harness 验证；报告的 `config.model` / `runs[].model` 会显示 stub 名称，这类分数不得作为模型质量引用。

## Verify 回放契约

`ocr eval verify <report.json> --dataset <frozen.json>` 对报告内嵌的 predictions 重新执行 verify judge，**不重跑 review**：

- 只对 severity ≥ `--min-severity`（high | critical，默认 high）的预测发起 judge 调用，总预算 `--verify-budget`；
- 检出从 `--repo-cache` / `--snapshot-dir` 重建，供 ContextProvider 读取 ±40 行窗口；
- 输出仍是 `ocr.eval/v1`，新增 optional `verify` 段：

```json
{"min_severity": 2, "budget_tokens": 200000, "instances": 18,
 "findings_before": 111, "findings_eligible": 31,
 "withdrawn": 0, "withdrawn_matched": 0, "withdrawn_unmatched": 0,
 "upheld": 31, "errors": 0, "budget_exhausted": 0, "judge_tokens": 114269}
```

- `withdrawn_matched` 是撤回里匹配过参考的数量（真阳性损失），`withdrawn_unmatched` 是移除的误报；
- 没有 predictions 的 run 原样保留；`negative_echo` 会被丢弃——它描述的是已不存在的预测集合。

## Gate 契约

`ocr review --fail-on <critical|high|medium|low>` 在评论输出之后判定**经 PostProcessor 过滤后的** comments：

| 情况 | 退出码 |
|---|---:|
| 无 finding 达到阈值 / `--fail-on` 为空 | 0 |
| 存在 severity ≥ 阈值的 finding | 3 |
| review 运行失败、输出失败或参数错误 | 1 |

`--preview` 在 comments 产生前返回，不触发 gate。`--fail-on` 只属于 `review`，不属于 `scan`。
