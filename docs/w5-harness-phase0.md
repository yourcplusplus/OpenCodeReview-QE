# W5 Harness Phase 0 — 漏检归因（2026-12-02）

> 问题：现有 Agent 的 76 条专家正样本漏检，有多少能归因于“相关上下文没有进入工作环境”？
> 数据：20 个 baseline session、110 条 AACR v2 专家正样本、111 条预测、34 条匹配。
> 产物：`eval-results/w5-harness-phase0.json`。
> 结论：**NO_GO for Diff-aware Context & Coverage Harness**；不写 Context Harness。

## 1. 预登记门槛

来自本轮提案，先于分析固定：

1. 至少有 **5 条**可确认的专家正样本漏检，可以追溯到相关上下文没有获取；
2. 缺失上下文分布在至少 **3 个 PR**，不是单个特殊案例；
3. 通过确定性代码检索能够补齐这些上下文；
4. 在 3 个 PR 小样本中，新增上下文没有明显误报增长，Token 增幅在预算内。

第 4 条需要原型；先看 1–2 是否成立。

## 2. 方法

### 2.1 匹配复现

用与 `internal/eval/match.go` 相同的规则复现 baseline：

- path 精确；
- prediction start line 落在 reference interval ±3；
- category canonical 后兼容；
- 按距离贪心一对一。

结果与 `eval-results/abl-temp0-off.json` 完全一致：**34/110 matched、76 missed**。

### 2.2 漏检分类

对 76 条 missed references 逐条检查：

1. **excluded**：路径被 pipeline 排除（unsupported ext / secret / filter）；
2. **budget_failed**：路径被选中，但其 group 失败（baseline 17 个失败项全部是 budget）；
3. **code seen**：在 session 的 `llm_request.messages` 或工具结果中能找到 reference 行附近的实际代码；
4. **targeted retrieval**：reference note 中的代码标识符（CamelCase / snake_case / 反引号代码 / 成员调用）出现在 `code_search` 或其他文件的读取结果中；
5. **same_file_only**：只读过该文件本身，没有跨文件/目标检索；
6. **no_same_file**：没有读取该文件；可能同时是 excluded/budget。

Session 保存了完整 `llm_request.messages`，所以“代码是否在模型输入里”是可验证的，不依赖猜测。

## 3. 结果

### 3.1 总览

| 结果 | 数量 | 占 76 |
|---|---:|---:|
| exact changed line 出现在 prompt/tool 结果 | 64 | **84.2%** |
| 其中：note 标识符有目标检索 | 56 | **73.7%** |
| 其中：只读了同一文件 | 14 | 18.4% |
| 没有读同一文件 | 6 | 7.9% |
| excluded | 5 | 6.6% |
| budget_failed | 6 | 7.9% |
| 完全没看到代码（selected 且 code 不在上下文） | **0** | **0%** |

### 3.2 强上下文缺口

保守判定，只有 **2 条**明确的跨文件上下文缺口，且都在同一个 PR：

| PR | 位置 | 类别 | 缺口 |
|---|---|---|---|
| Checkmate pr2883 | `SuperSimpleQueue.js:91` | Code Defect | `updateJob` 签名/异步行为改变，未检索调用方 `monitorService.js:176` |
| Checkmate pr2883 | `SuperSimpleQueue.js:91` | Maintainability | `monitor.toObject()` 与 Mongo schema 耦合，未检索 schema/测试 |

这两条确实可以通过 `git grep updateJob` / `toObject` 或调用方读取补齐。但：

- 只有 **2 条**，低于“≥5 条”；
- 只有 **1 个 PR**，低于“≥3 个 PR”；
- 其余 14 条 same-file-only 中有大量 file-local 设计/风格/类型判断，相关代码已经在输入里；
- 其余 5 条 excluded、6 条 budget_failed 是覆盖/预算问题，不是上下文采集问题。

因此预登记门槛 1–2 **不成立**，没有进入第 4 条的原型实验。

### 3.3 漏检的主体是什么

数据更支持以下解释：

- **模型看到了代码但仍然漏判**：64/76 的关键行在 prompt/tool 结果中；
- **模型已经做了大量相关检索**：每个 PR 有 5–49 次 `code_search`、7–23 次 `file_read`；56/76 的 note 标识符出现在检索结果中；
- **部分是设计/领域判断**：例如 Go toolchain 语义、migration-on-connect 是否可接受、React DevTools 的可见性意图；这些不是“再读一个文件”能解决的；
- **部分是覆盖/预算**：17 个文件因 budget 未完成，5 条 reference 在 excluded 文件；Coverage Ledger 能让这些更可见，但不会自动提升 recall。

## 4. 结论

**NO_GO：不开发 Diff-aware Context & Coverage Harness。**

- 没有一条“文件被选中但代码完全没进入上下文”的漏检；
- 明确的跨文件上下文缺口 2 条、1 个 PR，达不到 5 条/3 PR 的立项门槛；
- 多数漏检是模型推理/注意力/设计判断，增加上下文检索不太可能修复，反而增加 Token 和延迟；
- 11/76 是 excluded/budget，属于覆盖与预算，不是 Context Harness 能解决的问题。

这也意味着“Context Acquisition”不是当前 Recall 损失的主要瓶颈。若未来还要做 Harness，应该先有新的证据来源（更大样本、真实开发者反馈、或能区分“看到但没判断”的标注），而不是继续加检索层。

## 5. 其他方向的处理

- **Adaptive Reasoning Budget**：已有 High vs Medium 实验是 +10% tokens / +0.5pp F1；本轮没有发现可按 PR 稳定分层的新证据，暂不立项。
- **Repo-aware Verification**：20 个 PR 的构建/测试环境可复现性尚未验证；暂缓。
- **多 Agent / 动态 Workflow / 通用 Planner / 通用 Memory**：不立项。

## 6. 局限

- exact-line 搜索和目标 token 检索是启发式；只对 20 个非 targeted 案例做了人工复核，没有逐条人工判读 76 条。
- AACR reference 是专家正样本，包含设计/风格判断；不同专家对“是否值得报”有差异。
- 没有 clean PR / 真实开发者反馈，无法测量 Context Harness 的误报和成本。
- 结论是“当前 20 PR 数据不支持立项”，不是“上下文永远无用”。
