# HANDOFF — W5 Runtime（2026-12-02）

> 新对话先读本文件，再读 `HANDOFF.md` 的 W1–W4 背景。本文件只覆盖当前下一步。
> 不要重新讨论职业方向；不要重跑已证伪的实验；不要先写 Runtime 再找数据。

## 0. 一句话状态

- **Memory 的 20 PR 正收益已被真负样本离线 replay 推翻**，简历不能再把“误报 39→19 / F1 +6.2pp”当真实增益。
- **Runtime 主线已冻结**：Step 1/2 完成，工具级并行在工程上 GO（P50 +36.6%），但只读工具只占 review 总耗时 0.27%，端到端理论收益 +0.08%；不实施 Step 4，不写 `internal/toolruntime`。
- 本轮最后一个零 API 探针是 Risk Router 分层扫描，结论 **INCONCLUSIVE**：高风险分层有弱信号，但不稳健、主要受 PR 规模驱动，低风险层仍有 4 条 Code Defect；不立项 Router。
- **Gate A 已 PASS**：PR #8 与 main push 的 Agent Harness 均成功，artifact 摘要 PASS（Fake OpenAI 4、Fake MCP 2、real API 0、checkpoint done）；项目主要开发阶段结束。

### 0.1 2026-12-02 更新：Step 1/2 已完成

- Step 1 已完成并通过测试：`TaskRecord.AddToolResultWithDuration`，同步成功的 `file_read/code_search/file_find/file_read_diff/code_comment` 写入真实 duration；async `code_comment` 的 `(async)` 占位保持 0。提交 `bf20172`。
- Step 2 已完成：`ocr eval tool-replay` 从 20 个 session 提取并重放，真实 checkout + 生产 Provider 构造路径（`tool.RegisterReadOnlyProviders`），无 LLM 调用。
- 数据：247 个多工具轮次/510 调用；**245 个纯只读批次/506 调用**；2 个混合轮次/4 调用；另有 117 个单工具只读轮次/117 调用（用于 envelope/R）。
- 正确性：506/506 批次调用、623/623 只读调用逐字节一致；0 丢失、0 重复、0 内容/顺序差异；3 个预期失败原样复现。
- 延迟：serial vs 2 的 P50 **+36.56%**、P90 ratio **0.9304**、累计 **−31.91%**；serial vs 4 的 P50 +37.17%、P90 0.9394、累计 −33.17%。选择并发 **2**。
- Envelope：工具关键路径 5.043s → 3.566s（1.414×）；git 峰值 11/16；goroutine delta 0；race 包级检查通过（本机无系统 gcc，使用本地提取的 gcc 13.3 工具链）。
- **关键结论：`R = 只读工具关键路径 / review 总耗时 = 0.27%`（逐 PR 中位数 0.17%，最大 1.90%）。即使工具部分加速 41%，理论端到端上限只有 +0.08%。**
- 预登记工程门槛为 **GO**（选择并发 2），但**价值判断不建议把 Runtime 作为端到端提速或简历主成果**；建议停在 Step 2，保留遥测 + replay 工具。若继续，只能定位为“工具级并发调度”，简历写“工具执行延迟 −32%”，不能写“PR review 提速”。
- 证据：`docs/w5-runtime-replay.md`、`eval-results/w5-runtime-replay.json`、`eval-results/w5-runtime-replay-pilot.json`。
- **Runtime 冻结**：不实施 Step 4，不写 `internal/toolruntime`；保留 `AddToolResultWithDuration`、`ocr eval tool-replay`、探针和报告。

### 0.2 2026-12-02 更新：Risk Router 零 API 扫描

- 数据：20 PR、110 条 AACR v2 专家正样本；风险规则只用 diff 路径/文件类型/变更规模，标注在分层后 join。
- 主规则（敏感源码路径 OR ≥500 行 OR ≥15 文件）：高风险 7/20 PR（35%）覆盖 64/110 条（58.2%）；高 vs 其余均值 9.14 vs 3.54，精确置换 p=0.016。
- 但信号不稳健：
  - 去掉 Checkmate pr2883 后，高风险覆盖降到 39/85（45.9%），p=0.069；
  - 按行数归一化后，高风险 observed/expected 只有 1.13；每文件评论密度 0.853 vs 0.837，几乎无差异；
  - 低风险层只有 3/20 PR，却有 5 条专家评论（4 条 Code Defect，含 React hooks 和 checkpoint 错误处理 bug），不能简单降级跳过；
  - 阈值扫描没有拐点：要覆盖 80% 评论需要 80% PR 进入高风险；high+medium 覆盖 95.5% 评论需要 85% PR。
- 结论：**INCONCLUSIVE**，不立项 Risk Router，也不写分层 Router 代码。证据：`docs/w5-risk-router-scan.md`、`eval-results/w5-risk-router-scan.json`。
- Review Convergence / Outcome Ledger 仍不立项：缺多轮 ground truth 与真实开发者反馈；不要再为“项目完整”新增 Judge/Memory/Policy 组件。

### 0.3 Review Convergence 数据核验（2026-12-02）

- 20 PR 中 **11 个单 commit**，9 个多 commit。
- 9 个多 commit PR 的相邻 commit diff 大量失败：例如 browser-use pr857 37/37 失败、gofr pr1395 16/16、gofr pr1617 11/11、browser-use pr3172 5/5；只有 Checkmate pr2883（7/21）和 cline pr4676（2/3）部分可取。
- AACR ground truth 只对应最终 PR，没有逐轮 commit 的 Finding 标签；因此无法可信测量重复 Finding 率、Rounds to Pass、增量审核新 bug recall。
- 结论：Review Convergence 是新的多轮 Review 产品功能，不是当前离线评测能验证的小模块；继续不立项。

### 0.4 2026-12-02 更新：Harness Phase 0（漏检归因）

- 数据：111 预测 / 110 专家正样本 / 34 匹配 / 76 missed；与 `abl-temp0-off.json` 完全一致。
- 76 条 missed 中：5 条 excluded、6 条 budget_failed、1 条无源码行；其余 64 条的关键代码都在 session 的 `llm_request.messages` 或工具结果里。
- 56/76 有 note 标识符的跨文件/搜索检索；14/76 只读了同一文件；**0 条“文件被选中但代码完全没进入上下文”**。
- 保守判定明确的跨文件上下文缺口只有 **2 条、1 个 PR**（Checkmate pr2883 `SuperSimpleQueue.js` 的 `updateJob` 调用方和 `monitor.toObject()` schema 耦合），低于“≥5 条、≥3 PR”的预登记门槛。
- 结论：**NO_GO for Diff-aware Context & Coverage Harness**；不写 Context Harness。漏检主体是模型推理/注意力/设计判断，以及 11/76 的 excluded/budget，不是上下文采集。
- 证据：`docs/w5-harness-phase0.md`、`eval-results/w5-harness-phase0.json`。
- 下一步不再新增 Context/Reasoning/Verification/Memory/Judge 组件；先接受“当前数据不支持这些正收益组件”的结论。

### 0.5 2026-12-02 更新：W6 Agent Replay Phase 0（Messages-strict）

- 新增 `internal/agentreplay`，不改生产执行语义：从 session JSONL 读取 request/response，严格按 `(filePath, taskType, requestNo)` 匹配，逐字节比较 messages，响应只能消费一次，unconsumed 即失败。
- 3 个真实 Group 回放通过 3/3：
  - uv pr11088 多文件只读：17 requests、1 round、grace round、comments 1、tools 27；
  - Checkmate pr2883 logHooks：8 requests、2 rounds、失败 file_read、comments 1、tools 9；
  - cline pr5524 配置组：12 requests、1 round、code_comment、token budget partial、comments 2、tools 22。
- 3/3 request messages 100% 匹配；comments/tool results 与录制 trace 一致；两次回放一致；无漏消费/重复消费/unconsumed main response；当前 registry 能识别全部录制的 tool names。
- 保真度是 **messages-strict**：历史 session 没有 model 参数/temperature/tool definitions，不能称为 full-request-strict；tool defs 只记录当前 hash。
- Token budget 是 run 级聚合，单独 replay 一个 group 时用“grace 前 token - 1”作为 fixture 才能进入同一 grace round；这是回放装置，不是生产预算建议。
- Phase 0 边界：group 级、非 `agent.Run` 端到端、非进程崩溃/断电验证；轮间 review filter 仅支持 `approve_all_comments`。
- 证据：`docs/w6-agent-replay.md`、`eval-results/w6-agent-replay.json`。
- Phase 1 已批准为**诊断性故障注入**，Phase 2 修复未批准。

### 0.6 2026-12-02 更新：W6 Phase 1 P0（Cancel + async drain）

- P0-A 工具执行中 cancel：Provider 收到 cancel，`RunMainTask` 约 65ms 返回 `context canceled`，goroutine delta 0。
- P0-B async code_comment：cancel 后 re-location worker **不观察 cancel**（`context.WithoutCancel`），`CollectPendingComments` 阻塞到 worker release；release 后产生 1 条评论，goroutine delta 0。
- 当前判断：取消路径本身正常；async code_comment 的 drain 延迟上界取决于 worker 的 LLM/client 超时，不是 caller context。尚未证明是用户可见严重问题，不进入修复 Gate。
- 证据：`docs/w6-phase1-p0.md`、`eval-results/w6-phase1-p0.json`。
- 下一步 P1：Tool Result/Checkpoint 边界矩阵、kill -9 + Resume；仍不改生产语义。

### 0.7 2026-12-02 更新：W6 P1-A0/A1（E/M/R/C）

- A0 完成：`internal/agentreplay/state.go` 从 JSONL 观察 R/C；`tool_call` 必须是含 `result` + `ok` 的结果记录，request-shaped 记录不算 R；M 不可 kill 后观察，E 需外部计数。
- A1 手工四象限完成：R1C1 可复用；R1C0 不复用、Group 重跑；R0C1 人工状态仍被 `ReusableItem` 复用（checkpoint+manifest 门槛不检查 Tool Result 完整性）；R0C0 重跑。
- A1 证据等级是 **manual_constructed_session**，不证明生产执行会自然产生 R0C1；R0C1 不得报告为生产故障。
- 证据：`docs/w6-phase1-p1a.md`、`eval-results/w6-phase1-p1a.json`。
- 下一步 A2：真实执行 + marker/SIGKILL（writer 前、结果 JSONL 可读/checkpoint 前）；P1-B 做 fake LLM + MCP 的真实 Resume spike。Phase 2 未批准。

### 0.8 2026-12-02 更新：W6 P1-A2（真实 SIGKILL）

- A2 在 `reviewtask_group` 级子进程完成四场景：
  - A：工具产生 E 后、返回前 kill → E=1, R=0, C=absent；
  - B0：工具已返回但结果在 writer 用户态 buffer、未 flush 时 kill → E=1, R=0, C=absent；连 `llm_response` 都未持久化（`response_observed=false`）；
  - B：8KB 结果强制 bufio 直写后、checkpoint 前 kill → E=1, R=1, C=absent；
  - C：正常完成 + harness 写 `RecordReviewItemDone` → E=1, R=1, C=done。
- **关键发现：R 不只是 fsync 问题。** `WriteToolCall`/`WriteLLMResponse` 不主动 flush；checkpoint/Finalize 才 flush，单条记录超过 bufio 缓冲区才会直写。因此普通 kill 也可能丢掉仍在用户态 buffer 的 Tool Result/LLM 记录。
- 目前不判为生产 Bug；P1-B 要验证 R=1/C=0 或无 checkpoint 时 Resume 是否重复执行副作用/评论。
- 证据：`docs/w6-phase1-a2.md`、`eval-results/w6-phase1-a2.json`。
- 下一步 P1-B：fake OpenAI endpoint + 测试 MCP + 真实 `ocr review --resume`；跑不通则降级 `resume_scope: reviewtask`。Phase 2 未批准。

### 0.9 2026-12-02 更新：W6 P1-B Spike（CLI reuse 控制组）

- 用真实 `ocr review --resume c54e913c-...` 在重建的原 checkout 上运行；fake LLM endpoint 指向不可达 `127.0.0.1:1`。
- 结果：exit 0、terminal complete、selected 3、**reused 3**、completed 0、elapsed 19ms；新 session 有 3 条 `review_item_reused`（sourceSessionId 旧 session）和 `session_start.resumedFrom`；无 LLM 请求。
- 证明：CLI 入口、Session 加载、真实 `applyResume`、C=done 复用控制组。
- 未证明：R=0/C=absent 与 R=1/C=absent 重跑、fake OpenAI 控制、独立 fake MCP、重复 E、comments/manifest 一致性。
- 证据：`docs/w6-phase1-p1b-spike.md`、`eval-results/w6-phase1-p1b-spike.json`。
- 下一步：fake OpenAI + 独立 fake MCP + 用 A2 的 R=0/C=absent、R=1/C=absent Session 做 Resume 重跑对照。Phase 2 未批准。

### 0.10 2026-12-02 更新：W6 P1-B Stage 2 Gate（中断 Session 不可 Resume）

- Stage 2 原计划用 A2 的 kill 后 Session 做 Resume；真实 CLI admission 直接拒绝：
  `resume session ... was interrupted before it closed, so it never recorded a run manifest and its input identity cannot be verified`
- 对照：cleanly closed partial Session（有 session_end/manifest）可以通过 admission，新 Session `resumedFrom` 旧 ID；随后因 fake endpoint 不可达在 LLM 请求处等待。
- 结论：`--resume` 只支持干净关闭且 manifest 可验证的 Session；**crash recovery 不是当前产品能力**，A2 的 R0_C0/R1_C0 不能进入 applyResume。
- 这是 upstream resume contract，不是测试 Harness 缺口；不修改生产语义，不伪造 manifest。
- 若继续 Stage 2，必须改成 **clean partial/failed resume**（失败项重跑），而不是 crash session resume；若目标是 crash recovery，应先做产品设计变更评估。
- 证据：`docs/w6-phase1-p1b-stage2-gate.md`、`eval-results/w6-phase1-p1b-stage2-gate.json`。
- Phase 2 仍未批准。

### 0.11 2026-12-02 更新：W6 P1-B Stage 2A-Gate 0（clean partial retry）

- 源 Session `34268b89-...`（cline pr5524 partial）：manifest selected 18 / completed 14 / failed 4。
- 真实 CLI Resume `5b003645-...`：14 completed 全部 reused；4 个 failed paths 进入 grouping/plan/main `llm_request`；随后 3 条 `review_item_failed`（timeout/cancel）。
- 第二次 Resume `60b0f354-...`：14 reused；failed group `updateApiConfigurationProto.ts,updateSettings.ts` 重跑并产生 2 条 `review_item_done`；另 2 个 failed 仍失败。
- Gate 0 **PASS**：clean partial Resume 确实复用 completed、重试 failed，并至少出现 failed→done。
- **操作错误**：两次 resume 因 `--provider deepseek` 优先使用真实 `~/.opencodereview/config.json`，`OCR_LLM_URL/TOKEN` 未覆盖，实际调用 DeepSeek API：19 responses、prompt 151,754 / completion 7,849 / cache_read 127,360（prompt+completion 159,603）。已停止继续跑；Stage 2A 完整测试必须在已验证的 fake endpoint 上重跑。
- 证据：`docs/w6-phase1-p1b-stage2a-gate0.md`、`eval-results/w6-phase1-p1b-stage2a-gate0.json`。
- 下一步：先做 endpoint 安全 Gate（临时 HOME provider 指向 localhost + fake server 命中校验），再补 Fake OpenAI/MCP 与重复 E 实验。Phase 2 未批准。

### 0.12 2026-12-02 更新：W6 Endpoint Safety Gate

- `internal/agentreplay/endpoint_gate_test.go`：临时 HOME + custom provider 指向 loopback Fake OpenAI；真实 CLI `ocr llm test` 执行。
- 结果：CLI exit 0、Fake endpoint **2 hits**、输出无 `deepseek`；未命中则 fail-closed。
- 证明：真实 CLI 自己使用本地 fake endpoint，临时 HOME 隔离真实配置和凭据；零 API 前置成立。
- 尚未证明：`review`/`--resume` 的每次请求都被 fake 接管；Fake MCP 独立进程；failed item 重跑是否重复 E。
- 证据：`docs/w6-phase1-p1b-endpoint-gate.md`、`eval-results/w6-phase1-p1b-endpoint-gate.json`。
- 下一步 Stage 2A：Fake OpenAI review 响应 + 独立 Fake MCP + clean partial failed-item resume。Phase 2 未批准。

### 0.13 2026-12-02 更新：W6 Stage 2A（failed item resume → E=2）

- 用真实 CLI `ocr review` + Fake OpenAI + 远程 Fake MCP（`test_side_effect`）构造自然失败：
  - Fake MCP calls = 1；Tool Result persisted 1/1；
  - 工具结果后 Fake OpenAI 返回 `task_done FAILED`，走真实 Fail 路径；
  - `review_item_failed`：`task failed: task_done reported FAILED`；
  - session_end + manifest，terminal failed；真实 CLI Resume admission 通过。
- 在该 failed Session 上执行真实 CLI Resume：
  - Fake MCP 第二次执行，E 从 1 变 **2**；side-effect delta +1；
  - Resume 后 checkpoint 变 **done**；
  - real API requests = **0**，Fake OpenAI requests = **4**（`main_first=2, main_after_tool=2, non_mcp=0`），有 300 次请求预算断言。
- 结论：clean partial/failed resume 会重试 failed Item，并再次执行已执行过的非幂等 Tool Call；Runtime 没有为合成测试工具提供跨进程去重保证。
- **Harness 修正**：早期 154 hits 是 Fake Server 空响应触发 `len(calls)==0` 的 100 轮重试循环，不是预期 grace/retry；改成 `task_done FAILED` 后降为 4 hits。
- **不是生产事故**：合成工具、无重复用户可见 comments、真实 MCP 未测；不能写成线上重复副作用。
- 证据：`docs/w6-phase1-p1b-stage2a.md`、`eval-results/w6-phase1-p1b-stage2a.json`。
- Phase 2 未批准；下一步只能在“停止 / Capability Model / 最小保守重试修复”中选，且需另行批准。

### 0.14 2026-12-02 更新：Harness 产品化入口 / Phase 1 收口

- 新增 `scripts/w6-harness.sh`：一条命令构建 CLI、跑单测、Endpoint Safety Gate、Stage 2A 回归，并输出统一摘要；`make harness` / `make harness-stability` 为可选入口（本机无 make，未验证）。
- 新增 `.github/workflows/harness.yml`：PR/push 运行 `scripts/w6-harness.sh`，并 `if: always()` 上传 `eval-results/harness/` 与 Stage 2A JSON；未在 GitHub runner 实际执行。
- Stage 2A 请求硬上限从 300 收紧到 **10**（正常 4），Fake OpenAI/CLI 均加超时。
- Endpoint Gate：2 hits、零真实 API、零命中 fail-closed。
- Stage 2A 硬化后：Fake OpenAI requests **4**（`main_first=2, main_after_tool=2, non_mcp=0`，硬上限 10）；Fake MCP 1→2；E=1→2；checkpoint failed→done；real API 0。
- 早期 154 hits 是空响应 `len(calls)==0` 重试循环，不是 grace/retry；已修正并固化为回归断言。
- `-count=3` stability 通过（Endpoint Gate + Stage 2A）。
- 决策：Stage 2A 收口、Phase 1 实验主线结束、Capability Model 不实现、Phase 2 不启动；下一阶段只做 Harness 产品化（CI/稳定性/报告）。
- Harness 产品化：统一摘要、请求硬上限 10、CLI 超时、报告归档 `eval-results/harness/` 已完成；干净 clone + 隔离 HOME 复现 PASS；Gate A 仍需实际 GitHub PR/push 验证。
- 证据：`docs/w6-harness.md`、`docs/w6-phase1-p1b-stage2a.md`、`eval-results/w6-phase1-p1b-stage2a.json`。

### 0.15 2026-12-02 最终决策基线

- **Phase 2 / Tool Journal / 通用幂等 / Capability Model：不做**。证据只到合成非幂等工具 E=1→2，没有真实业务 MCP 或用户可见副作用证据。
- **Diff-aware Context & Coverage Harness：不重启**。Phase 0 NO_GO：76 条漏检中 64 条关键代码已在模型上下文，明确跨文件缺口仅 2 条/1 PR，未达 ≥5/3 门槛。
- **Context Manifest：暂不立项**。若未来做，只能叫 **Session-based Context Observability**，不是完整 Context Provenance；`llm_request.messages` 不等于模型实际收到的完整 wire request，tool definitions/model 参数不完整，分段 token 只能估算。
- **当前优先级**：Gate A（GitHub Runner 实际 PR/push 验收）→ 简历定稿 → 上游 Context/Plan/Tool/Finding 架构学习 → Google AI Mode 岗位调研 → 可选 Context 数据探针。每一步有停止条件，不并行开新方向。
- **简历定位**：OpenCodeReview-QE — Go Agent Harness & Code Review Quality Engineering；三条主线 = Evaluation / Trace Replay / Integration & Reliability。Gate A 未过前不写 CI 已完成，不写生产副作用修复。
- **项目主要开发阶段**在 Gate A 通过后结束；之后只做面试准备与岗位匹配，不再增加模块。

### 0.16 2026-12-02 更新：Gate A PASS（Harness 产品化收口）

- PR **#8** 已合并，merge commit `00773435`；合并前 head `4c07815`（tree `21672cc`）。
- 合并前修正 Windows `go vet` 失败：`internal/agentreplay/state_test.go` 删除未使用的 `fmt.Sprint(state)`；Windows vet 随后通过。
- PR CI：**Agent Harness `replay-and-resume` success**（run 46912295765）。
- main push CI：**Agent Harness success**（run 46913573219，约 1 分钟）。
- Artifact `ocr-harness-report`（id 15624172177，3,763 bytes）内容核对：
  - Status **PASS**，failed stage none；
  - CLI Build / Agent Replay / Endpoint Safety / Failed Item Resume 全 PASS；
  - Endpoint Safety 2 fake hits，real API **0**；
  - Fake OpenAI requests **4**（`main_first=2, main_after_tool=2, non_mcp=0`）；
  - Fake MCP calls **2**，副作用计数 1→2，resume checkpoint **done**。
- 分支保护 API 返回 “Branch not protected”，`PR Commit Policy` 不是 required check，不阻塞合并；合并方式为 merge commit。
- 既有 Windows `Test` 仍失败（`internal/eval` 的 CRLF/硬编码 home 路径、`internal/memory` 的权限断言），**main 分支此前同样失败**，与本次 Harness 改动无关；本次只修复了 vet，未把 Windows test 绿灯写成 Gate A 条件。
- **Gate A：PASS。项目主要开发阶段结束**；不再新增 Harness 模块，后续只做简历定稿、上游架构学习和岗位调研。

## 1. 已确认的结论

### 1.1 Memory 构念效度（必须先看）

- `internal/eval/rescore.go` 的 `MemorySeed` seed 的是**全部 `UnmatchedPredictions`**，不是 39 条 FP：20 PR 上是 77 条 = 39 FP + 23 定位错 + 15 类别错；store 154 条 = 77×2。
- 定位错/类别错很多是**有效评论但行号/类别没对上**，把它们当“开发者驳回”喂 memory，等于把正确评论学成负样本。
- 离线 replay（18 个有预测的 run，111 条预测、34 匹配、108 参考）：

| Seed | 抑制 TP | 抑制 FP | P | R | F1 |
|---|---:|---:|---:|---:|---:|
| 无 | 0 | 0 | 0.3063 | 0.3148 | 0.3105 |
| 当前 seed（77 unmatched） | 5 | 77 | 1.0000 | 0.2685 | 0.4234 |
| 真负样本 v1（56 条专家驳回，14/20 PR） | 7 | 19 | 0.3176 | 0.2500 | **0.2798** |

- 结论：当前 memory 的 precision 提升主要来自“seed 把所有 unmatched 都标成负样本”，不是真实误报抑制；换真负样本后 F1 下降。
- 证据：`docs/w5-fp-attribution.md`、`eval-results/w5-fp-attribution.json`。
- 下一步若要确认，用 Go 调生产 `memory.Filter` 做一次离线 replay；**先不要花 ¥3.2 跑 online memory-on 臂**。

### 1.2 39 条 FP 的离线归因

- 0 条路径不存在/行号越界；1 条不在 diff 内；7 个“缺失符号”全是 `Promise.all`/`AxiosError` 等库/API 名。
- 20 条（51%）是真实但未被 ground truth 标注的 bug/security；17 条（44%）是有效但低价值 style/maintainability；1 重复、1 越界、0 编造。
- 结论：**Evidence-Grounded Review 不做**；确定性校验最多命中 1/39。
- 注意：AACR v2 是正样本子集，30.6% precision 不等于“69% 评论是错的”。

### 1.3 Runtime Phase 0

- 探针 `internal/session/concurrency_probe_test.go`（默认 skip）：500 goroutine 并发 `TaskRecord.AddToolResult`，实测 329/338/314 条丢失（want 500）。
- `TaskRecord.ToolResults` 无锁 append；`FileSession`/`CommentCollector`/`jsonlWriter` 有锁；`jsonlWriter` 并发顺序非确定；成功工具耗时恒为 0（`AddToolResult` 传 0）。
- 20 PR trace：247 个多工具轮次，245 个全只读（99%），510 次调用（占 664 的 76.8%），多工具轮次占 51.4%；43/664 完全重复（6.5%）；3/664 失败（0.45%）。
- 契约与依赖：`docs/w5-runtime-phase0.md`。
- 结论：不能把 `executeToolCall` 直接并发；必须先拆 **execute / record**。Runtime 可以 session-free，但 `llmloop` 保留 session，不要整体去 session 化。

### 1.4 Medium Verify

- 2026-12-02 跑 `eval verify --min-severity medium`（87 条），21 分 34 秒仍挂在 DeepSeek socket（`futex_do_wait`），无逐条进度，已 kill；**没有结果**。
- 不要直接重跑；若要再跑，先加 `--concurrency`（4 路）+ 逐条进度 + per-call timeout，并先跑 10–20 条小样本。
- 该实验优先级低于 Runtime 和 Memory 口径修正。

## 2. 下一步（严格顺序）

### Step 1 — 修成功工具耗时遥测（生产代码，小改）

- `internal/session/history.go`：`AddToolResult` 调 `addToolResult(..., true, 0)`；加 `AddToolResultWithDuration` 或统一接口。
- `internal/reviewtask/tools.go`：成功路径传真实 `time.Since(startTime)`；失败路径已有 duration。
- 保持 JSONL 格式兼容；补测试。**这一步不改变执行行为。**

### Step 2 — 离线回放（零 API，Go/No-Go 核心）

- 从 20 PR session JSONL 提取 245 个纯只读批次 / 510 次调用；重建 20 个 checkout（repo cache，必要时 `--snapshot-dir`）。
- 用**真实 Tool Provider**（file_read / code_search / file_find / file_read_diff）重放；不用 `time.Sleep` 模拟。
- 对照 Serial(1) / Candidate A(2) / Candidate B(4)；同一批次配对；预热 + 重复 3–5 次取中位数；区分排队等待 vs 实际执行；固定外层 group 并发。
- 校验每次回放的 Call ID、Content、错误状态、最终顺序与串行一致；统计无法重建的批次覆盖率。
- 产出：`docs/w5-runtime-replay.md` + `eval-results/w5-runtime-replay.json`。
- 如果覆盖不了大部分批次，先报告覆盖率，不要硬跑。

### Step 3 — Go/No-Go（先写死）

| 维度 | Go 条件 |
|---|---|
| 正确性 | 510 个调用无丢失/重复/内容不一致 |
| 顺序 | 模型可见结果与 session 记录顺序与串行一致 |
| 延迟 | 纯只读批次 P50 至少改善 20%，P90 不明显退化 |
| 汇总 | 纯只读批次累计关键路径耗时至少下降 15% |
| 稳定性 | `-race` 通过、无 goroutine 泄漏、工具失败率不增加 |
| 资源 | Git 子进程不突破现有 limiter |

- 20%/15% 是立项门槛，不是结果预测；达不到就停。
- 若批次延迟改善但完整 PR 审查时间改善很小：定位为“Tool Batch 延迟优化”，不要包装成端到端提速。
- 若批次本身都没改善：保留 telemetry + replay 工具，不建 Runtime。

### Step 4 — 最小实现（只有 Go 才做）

- 只允许确认过的四种只读工具进 Batch；含 `code_comment`/`task_done` 的轮次整轮串行。
- 结果按原 Call 顺序回填；session 记录仍由主协程单写者完成；failure streak 按 recorder 顺序更新。
- 先支持并发度 2；不做缓存/自动重试/动态调度。
- 全局并发要受外层 group 并发 + 全局 tool semaphore + git limiter 约束，不能只看单批次。
- feature flag：`--parallel-tools off|on`，默认 off；现有行为不变。
- 若拆 `executeToolCall` 超过 ~300 行/5 文件或改变 session 语义：停下报告，不强行上。

### Step 5 — 集成 smoke 与简历

- 2–3 个代表性 PR 端到端 smoke：输出/session 语义、git 资源、失败/取消/超时、端到端耗时。
- 可选 20 PR 延迟臂（约 ¥3），但性能结论优先以离线配对回放为准。
- 简历 Runtime bullet 只在 Go 后写；数据先留空，合成基准不要写成真实 PR 收益。
- **Memory bullet 必须同步修正**：不能继续写“误报 39→19 / F1 +6.2pp”作为真实增益。

## 3. 文件与命令

- OCR 仓库：`~/projects/opencodereview-quality`
- Runtime 证据：`docs/w5-runtime-phase0.md`、`internal/session/concurrency_probe_test.go`
- Memory 证据：`docs/w5-fp-attribution.md`、`eval-results/w5-fp-attribution.json`
- 数据集：`~/projects/ocr-data/v2-dataset.json`（sha256 `98ef74e4…`）
- repo cache：`~/.cache/opencodereview/eval/repos`
- 简历：
  - `~/projects/go-feed-platform/resume-preview/01-resume-go.tex`（Go 后端版）
  - `~/projects/go-feed-platform/resume-preview/01-resume.tex`（Agent 版）
  - `~/projects/job-search/resume-bullets.md`

```bash
cd ~/projects/opencodereview-quality
git status --short
go test ./...
OCR_RUNTIME_PROBE=1 go test ./internal/session -run TestConcurrentAddToolResultProbe -count=20
```

## 4. 约束 / 禁止

- 不重跑 Medium Verify 全量；不先写 `internal/toolruntime` 框架。
- 不改 prompt、不增加 LLM 调用；离线回放不花 API。
- 不把 `executeToolCall` 直接并发；不整体重构 `llmloop` 去 session 化。
- 不把 Memory 的 benchmark 增益写成真实质量提升；不把合成基准写成真实 PR 延迟。
- 保持 `go test ./...` 绿；探针默认 skip。

## 5. 未决设计问题（Step 1/2 评审）

1. `Effect` 放 `tool.Provider` 接口还是 `reviewtask` 的 map；`task_done` 不是 Provider，必须特殊处理。
2. `toolruntime.Action` 与 `llmloop.ToolOutcome.Action` 如何映射，避免 runtime 依赖 loop。
3. `failureStreak` 在 batch 内如何定义“连续”：recorder 顺序，还是 batch 结束统一更新。
4. 成功 duration 的 JSONL 兼容性。
5. 并行 `code_search` 与全局 `gitcmd` limiter / 外层 group 并发的竞争。
6. 如果 `executeToolCall` 拆分成本过高，是否接受“reviewtask 内并行 provider、session 主协程记录”的 fallback（牺牲通用性，先报告）。

## 6. 简历当前状态

- 两版 TeX 已插入照片、仓库链接（GoVideoFeed / OpenCodeReview-QE），技术栈已去掉“基座”和 DeepSeek。
- **Memory bullet 仍是旧的“误报 39→19 / Precision 30.6→50.8 / F1 +6.2pp”**，在真负样本 replay 后不能再用；投递前必须改成“未匹配专家标注的评论”口径或删除正收益表述。
- Runtime 标题/技术栈（`Go Agent Runtime` 等）只在 Step 4 Go 后改，不能先写。
