# W5 Phase 0 — 39 个 false-positive 的离线归因

> 数据：`eval-results/abl-temp0-off.json` 的 111 条预测、34 条匹配、39 条被 `Match` 归为 `false_positive`。
> 方法：用同一套匹配逻辑复现 39/23/15/76；再用 repo cache 的 base/head 做结构校验；最后人工读评论做归因。
> 归档：`eval-results/w5-fp-attribution.json`（39 条，含 primary/secondary 原因和结构标记）。

## 结论先行

**Evidence-Grounded Review 的前提不成立。** 39 条 FP 里：

- **0 条**路径不存在、行号越界；
- **1 条**不在 diff 内（`logHooks.js:17`，但仍是对本次改动引入的死代码的有效观察）；
- **7 条**“缺失符号”全是误报：`Promise.all`、`AxiosError`、`SyntaxError`、`files.encoding`、`runBatched`、`index.lock`、`concurrency` 都是库/API/配置名，不是代码证据缺口。

也就是说，一个确定性的 evidence validator 最多只能命中 **1/39（2.6%）**。继续开发证据 schema，投入产出不成立。

## 归因分布

| 主因 | 数量 | 占比 | 含义 |
|---|---:|---:|---|
| `label_gap` | 20 | 51% | 真实、有代码依据的 bug/security/并发问题，但不在 ground truth 里 |
| `low_value` | 17 | 44% | 有效但属于 style/maintainability/dependency 的低价值建议 |
| `out_of_diff` | 1 | 3% | 评论落在未改动行，但仍与本次改动相关 |
| `duplicate` | 1 | 3% | 对同一条评论的修正/续写 |
| `unsupported` | 0 | 0% | 没有发现明显编造或与代码矛盾的评论 |

次级类型：bug 14、maintainability 5、security 4、performance 3、style 3、dependency 3、type safety 2，以及 CI/test/documentation 各 1。

## 典型例子

**label_gap（真实但未标注）：**

- `networkService.js:312`：`dockerResponse.status = 404;` 立刻被 `status = false` 覆盖，`code` 留空——真实 bug。
- `package.json:295`：`jschardet` 没写进 `package-lock.json`，`npm ci` 会失败——真实 CI/运行时问题。
- `extension.ts:318`：用户按 Esc 关闭确认框时 `showWarningMessage` 返回 `undefined`，代码继续存 token——真实安全回退。
- `api-configuration-conversion.ts:464`：proto 字段没改名，`ulid` round-trip 失效——真实 critical。
- `responder.go:97`：typed-nil map 装进 `interface{}`，`omitempty` 失效，永远输出 `metadata:null`——真实 Go 语义问题。
- `mongo.go:167`：`url.Parse` 的错误信息带完整 URI，日志泄露凭据——真实安全问题。

**low_value（有效但价值低）：**

- `networkService.js:268`：`let` 改 `const`。
- `chat.py:210`：f-string 日志改成 `%`-style 惰性格式化。
- `state.ts:538`：注释里的 key 数量过期。

这些评论不是错的，但属于“可提可不提”；benchmark 的 110 条正样本不可能覆盖所有这类建议。

## 对方向的影响

1. **Evidence Validator 不做。** 结构校验只能抓 0–1 条；符号校验会被库名/API 名干扰；真正的 FP 主体是“ground truth 没标”和“低价值建议”，不是“缺代码依据”。
2. **FP 指标本身偏悲观。** AACR v2 是正样本子集，专家没标的有效评论也会被计为 FP；precision 30.6% 不等于“69% 的评论是错的”。面试时要讲清楚这一点，不能把 39 条都叫“误报”。
3. **memory 的 precision 增益要加限定。** 位置指纹抑制的 51 条里，可能包含“真实但未标注”的评论；它提升的是 benchmark precision，不等于真实世界 precision。这是当前 memory 结论最大的外部效度风险。
4. **下一个便宜的探针是 Medium Verify。** 真正可动的是 17 条 low-value：让 judge 判断“值不值得报”。如果它能撤回这批、同时不误伤 ground truth 里的 maintainability 正样本，就有第二个正收益；如果 TP 损失大，就停。

## 局限

- 主因/次因是人工判读，允许重叠；个别 `label_gap` 可能在细读代码后站不住，但“路径/行号 0 无效、1 条不在 diff”是客观结果。
- 只看了 20 PR 的 39 条 FP，不是全部 944 条 ground truth 的完整误差分析。
- “low_value”是相对 benchmark 的标注口径；真实团队可能认为其中一些值得提。
