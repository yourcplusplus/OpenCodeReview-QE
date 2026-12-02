# W6 P1-B Stage 2A-Gate 0 — Clean Partial Resume 失败项重试

> 状态：Gate 0 通过；但两次 resume 实际调用了真实 DeepSeek API（操作错误），已停止继续跑。
> 报告：`eval-results/w6-phase1-p1b-stage2a-gate0.json`
> 范围：真实 CLI `ocr review --resume`，clean partial session。

## 1. Gate 0 目标

验证一个前提，而不是完整 Stage 2A：

> 对于正常关闭、但包含 `review_item_failed` 的 Session，真实 Resume 是否会选中失败项并重新进入 Agent 执行路径？

不能只看“新 Session 创建成功”；必须看到失败项的 `llm_request` / Agent 执行。

## 2. 输入

- 源 Session：`34268b89-2743-4ac6-9777-16abb739558d`（cline pr5524，baseline partial）
- manifest：selected 18、completed 14、failed 4
- failed paths：
  - `src/core/controller/models/updateApiConfigurationProto.ts`
  - `src/services/browser/BrowserSession.ts`
  - `src/services/posthog/telemetry/TelemetryService.ts`
  - `src/core/controller/state/updateSettings.ts`
- 重建原 checkout：`/tmp/ocr-eval-3314756612/instance-28450627`

## 3. 结果

### Resume 1：`5b003645-5604-4000-a765-da9dcdb591c6`

- `session_start.resumedFrom = 34268b89-...`
- 14 条 `review_item_reused`（completed items 全部复用）
- 失败项进入 Agent 路径：
  - `llm_request` `__grouping__`（grouping_task）
  - `llm_request` failed group `updateApiConfigurationProto.ts,updateSettings.ts`（main_task n=1..3）
  - `llm_request` failed group `BrowserSession.ts`（main_task n=1..3）
  - 随后 3 条 `review_item_failed`，错误为 `context canceled`
- 没有 `review_item_done`（本次运行被超时/取消）

### Resume 2：`60b0f354-45a6-4b84-8138-f7eb04024a78`

- 同样复用 14 条 completed items
- failed group `updateApiConfigurationProto.ts,updateSettings.ts` 重跑并产生 **2 条 `review_item_done`**
- failed group `BrowserSession.ts,TelemetryService.ts` 重跑后仍 `review_item_failed`
- 有 `session_end`，terminal 由失败项决定

## 4. Gate 0 结论

**PASS。**

- completed items：14/14 复用；
- failed items：4/4 被选中并进入真实 Agent 请求路径；
- 至少 2 个 failed item 在重试后转为 done；
- 证明 Resume 对 clean partial/failed Session 的语义是“复用 completed，重试 failed”，不是把所有 failed 视为终态。

这也确认了 Stage 2A 的前提成立：失败项重试路径真实存在，可以继续研究副作用重复问题。

## 5. 操作错误：真实 API 调用

**两次 resume 都实际调用了真实 DeepSeek API。**

原因：命令带了 `--provider deepseek`，`ResolveEndpointWithOptions` 在显式 provider 下优先使用 `~/.opencodereview/config.json` 的 `deepseek` 配置；`OCR_LLM_URL/OCR_LLM_TOKEN` 没有覆盖该配置。

实际用量：

| Session | LLM responses | prompt | completion | cache_read | prompt+completion |
|---|---:|---:|---:|---:|---:|
| `5b003645` | 5 | 20,665 | 1,499 | 18,688 | 22,164 |
| `60b0f354` | 14 | 131,089 | 6,350 | 108,672 | 137,439 |
| **合计** | **19** | **151,754** | **7,849** | **127,360** | **159,603** |

这条违反了“Stage 2A 不花 API”的约束。已停止所有 resume 运行；在 Fake OpenAI endpoint 被验证命中之前，不再执行真实 CLI resume。

## 6. 修正后的下一步

在任何新的 Stage 2A 运行前，先做 endpoint 安全 Gate：

1. 在临时 HOME 写一个指向 `127.0.0.1:<port>` 的 provider 配置，或避免 `--provider` 强制走真实 config；
2. Fake OpenAI server 记录并校验每一次请求；
3. 在 resume 前先验证 fake server 收到命中，且真实配置没有被使用；
4. 再补 Fake MCP 非幂等计数器和 R0/R1 场景。

Gate 0 的执行语义证据保留；但 Stage 2A 完整测试必须在零 API 的 endpoint 上重跑，不能把这次真实 API 结果当作最终实验数据。

Phase 2 仍未批准。
