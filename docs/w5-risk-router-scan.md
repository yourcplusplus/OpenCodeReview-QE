# W5 — Risk Router 零 API 可行性扫描（2026-12-02）

> 问题：**不看专家标注，仅用 Diff 风险特征，能否预测专家确认的问题集中在哪些 PR？**
> 数据：20 个 baseline PR、110 条 AACR v2 专家正样本。
> 产物：`eval-results/w5-risk-router-scan.json`。
> 结论：**INCONCLUSIVE**，不立项 Router、不写 Router 代码。

## 1. 方法与规则（先固定，再看标注）

分析单位是 **PR**，不是 110 条评论；110 条标注不是 110 个独立样本。

风险特征只来自 Diff：

- 变更文件路径、文件类型、顶层目录；
- 变更行数、文件数；
- 敏感源码路径类别。

规则定义：

| 类别 | 路径关键词（源码文件；排除 tests/docs/lock/manifest/examples） |
|---|---|
| security | auth, security, crypto, oauth, token, secret, credential, password, session, permission, policy, rbac, acl, jwt |
| data | cache, database, migration, schema, transaction, query, storage, persist, sql |
| concurrency | lock, mutex, atomic, thread, goroutine, async, queue, worker, terminal, process, exec, command, concurrent |

主规则：

- **High**：命中 security/data/concurrency 源码路径，或 `lines >= 500`，或 `files >= 15`；
- **Medium**：命中 config 路径，或 `lines >= 100`，或 `files >= 5`；
- **Low**：其余。

同时预登记并报告四个变体，避免单规则 cherry-pick：

- `strict`：`(sensitive AND (lines>=100 or files>=5)) OR size_high`；
- `size_only`：只看 `lines>=500 or files>=15`；
- `sensitive_only`：只看敏感源码路径；
- `security_only`：只看 security 源码路径。

**透明度说明**：在把 20 个 session 对账到数据集时，已经看到每个 PR 的 `reference_comments` 数量；规则本身只使用路径/规模类别，没有按标注调整，但本次不能声称“完全盲评”。因此同时报告全部变体、阈值扫描和留一分析，而不是只报主规则。

## 2. 主规则结果

| Tier | PR 数 | PR 占比 | 专家评论 | 评论占比 | 评论/PR |
|---|---:|---:|---:|---:|---:|
| High | 7 | 35% | 64 | **58.2%** | 9.14 |
| Medium | 10 | 50% | 41 | 37.3% | 4.10 |
| Low | 3 | 15% | 5 | 4.5% | 1.67 |

High vs 其余：

- 均值 9.14 vs 3.54，差值 5.60；
- 精确置换检验（固定 tier 大小，打乱评论数）`p = 0.0162`。

按规模归一化后，信号明显变弱：

| Tier | 评论/100 行 | 评论/文件 | 按行数期望评论 | observed/expected |
|---|---:|---:|---:|---:|
| High | 2.94 | 0.853 | 56.6 | **1.13** |
| Medium | 2.08 | 0.837 | 51.2 | 0.80 |
| Low | 5.68 | 0.833 | 2.3 | 2.19 |

解释：High 组的问题数量优势，主要来自 PR 更大；每文件评论密度几乎相同，按行数只比规模期望高 13%。Low 组虽然只有 3 个 PR，但小改动密度最高。

## 3. 变体与敏感性

| 规则 | High PR | High PR 占比 | High 评论 | 评论占比 | p |
|---|---:|---:|---:|---:|---:|
| primary | 7 | 35% | 64 | 58.2% | 0.016 |
| strict | 5 | 25% | 51 | 46.4% | 0.026 |
| sensitive_only | 6 | 30% | 58 | 52.7% | 0.018 |
| size_only | 3 | 15% | 36 | 32.7% | 0.053 |
| security_only | 2 | 10% | 12 | 10.9% | 0.958 |

- `security_only` 没有信号：只命中 2 个 PR，覆盖 11% 评论。
- `strict` 排除了两个小型但高价值的 PR：`uv pr11088`（6 条）和 `cline pr4786`（7 条，auth service）。
- `size_only` 的信号接近 0.05 边界，说明“大 PR = 多评论”本身只能解释一部分。

阈值扫描（敏感路径 OR 行数/文件数阈值）：

| 行数阈值 | 文件阈值 | High PR | High PR 占比 | 评论占比 |
|---:|---:|---:|---:|---:|
| 100 | 5 | 16 | 80% | 88.2% |
| 300 | 15 | 9 | 45% | 64.5% |
| 500 | 15 | 7 | 35% | 58.2% |
| 1000 | 30 | 6 | 30% | 52.7% |

没有明显拐点：要覆盖约 80% 的评论，需要约 80% 的 PR 进入 High；High+Medium 覆盖 95.5% 评论需要 85% 的 PR。分层更像连续谱，而不是可清晰切分的两层。

## 4. 留一分析：一个 PR 影响很大

主规则下删除单个 PR 后重新计算：

- 删除 `bluewave-labs__Checkmate-pr2883`：High 覆盖从 58.2% 降到 **45.9%**，p 从 0.016 升到 **0.069**；
- 删除其他 PR：p 仍在 0.003–0.038 之间；
- 删除 `Checkmate pr2883` 后 High/其余均值差从 5.60 降到 2.96。

也就是说，主规则的显著性可以被一个 25 条评论的大 PR 明显削弱；20 个 PR 的样本不足以稳定区分“风险特征”与“规模/单点异常”。

## 5. 低风险层不能简单跳过

Low tier：3 个 PR、5 条评论，其中 **4 条 Code Defect**：

1. `cline pr1808`：`src/api/providers/openai.ts` 的 Azure API 形状判断被改成检查 `deepseek`，应检查 `azure.com`；
2. `cline pr1808`：模型名 `includes` 子串匹配可能误判自定义模型；
3. `cline pr5177`：异步 checkpoint commit 缺少错误处理，可能 unhandled rejection、丢失 commit hash；
4. `facebook/react pr33059`：`existingStateHook.next !== null` 条件可能让单 state hook 的表单组件忽略 memoized state。

这些不是“低价值 style 建议”，而是真实缺陷。把 Low tier 直接降级/跳过会漏掉这些 Code Defect；Router 若要安全，只能给 Low 更低成本但仍保留审核，节省空间很小。

## 6. 结论

**INCONCLUSIVE，不立项 Risk Router。**

理由：

1. **信号不稳健**：主规则 p=0.016，但去掉一个 PR 后 p=0.069、覆盖降到 45.9%；20 个 PR 不足以支撑稳定结论。
2. **主要是规模效应**：按行数归一化后 High 只比期望高 13%，每文件评论密度与其余层几乎一致；Low 层密度反而最高。
3. **Low 层不能跳过**：3 个 Low PR 里有 4 条 Code Defect；任何“低风险少审/不审”的策略都会直接漏掉真实缺陷。
4. **没有 clean PR**：AACR v2 这 20 个 PR 每个都有至少 1 条专家评论，无法测量“低风险层在真正干净 PR 上的误报/漏报”；也没有 severity 字段，无法区分 Low 层缺陷的重要性。
5. **节省空间很小**：只降级 Low 只能覆盖 15% PR、4.5% 评论；覆盖 95.5% 评论需要 85% PR 进入 High+Medium。

因此本轮不写 Router，也不把“高风险多给预算”作为已验证结论。若未来要继续，需要先获得更多带 Diff 的 PR、真实 clean/negative 样本和 severity/开发者反馈；在这些数据到位前，不新增组件。

## 7. 局限

- 20 个 PR，PR 级分析，统计功效低；110 条评论高度聚集在少数 PR。
- 风险词表是工程先验，不是从数据学习；路径关键词会有误匹配（已排除 tests/docs/lock/manifest/examples，但仍不完美）。
- 没有 clean PR、没有 severity、没有逐轮/开发者反馈；不能计算 Router 的 cost per confirmed bug 或漏检成本。
- 结果为 `INCONCLUSIVE`，不是“风险特征完全无用”；更准确的说法是“当前 20 PR 数据不足以支持 Router 立项”。
