# W6 Agent Harness — 统一回归入口

> 状态：Harness 产品化的最小交付；Phase 1 实验主线结束。
> 入口：`./scripts/w6-harness.sh`
> 可选：`make harness` / `make harness-stability`（本机无 make，未实际验证；shell 脚本是主入口）

## 1. 一条命令跑什么

```bash
./scripts/w6-harness.sh
```

依次执行：

1. 构建当前 OCR CLI 到临时目录；
2. `go test ./internal/agentreplay`（非 gated 单测）；
3. **Endpoint Safety Gate**：临时 HOME + custom provider 指向 loopback Fake OpenAI；真实 CLI `ocr llm test` 必须命中本地 server；
4. **Stage 2A 回归**：真实 CLI review + Fake OpenAI + Fake MCP，验证：
   - first run：Fake MCP 1 次，E=1，`task_done FAILED`，`review_item_failed`，failed manifest；
   - Resume：failed Item 重试，Fake MCP 2 次，E 1→2，checkpoint done；
   - Fake OpenAI 请求硬上限 **10**（正常 4），分类 `main_first=2 / main_after_tool=2 / non_mcp=0`；
   - Fake OpenAI/CLI 均有明确超时；
   - real API 0；
5. 输出统一摘要（CLI Build / Agent Replay / Endpoint Safety / Failed Item Resume / Side Effect Verification）。

失败即非零退出；Endpoint Gate 零命中 fail-closed。

## 2. 稳定性

```bash
make harness-stability
# 或手动：
OCR_W6_BIN=<ocr> OCR_W6_ENDPOINT_GATE=1 go test ./internal/agentreplay -run TestW6EndpointSafetyGate -count=3
OCR_W6_BIN=<ocr> OCR_W6_STAGE2A_GATE1=1 go test ./internal/agentreplay -run TestW6Stage2AGate1 -count=3
```

本地已跑 `-count=3`：Endpoint Gate 与 Stage 2A 均通过。

## 3. 产物

| 产物 | 路径 |
|---|---|
| Endpoint gate test | `internal/agentreplay/endpoint_gate_test.go` |
| Stage 2A test | `internal/agentreplay/stage2a_gate1_test.go` |
| Stage 2A 报告 | `eval-results/w6-phase1-p1b-stage2a.json` |
| 状态契约/探针 | `internal/agentreplay/state.go` |
| 文档 | `docs/w6-phase1-p1b-*.md` |

## 4. 当前 Harness 能力

| 模块 | 交付 |
|---|---|
| Evaluation | AACR-Bench 子集、匹配、P/R/F1、失败归因 |
| Trace Replay | 真实 Session、Messages-strict、语义比较 |
| Fault Injection | Context Cancel、SIGKILL、writer buffer 边界 |
| State / Resume | E/M/W/R/C、checkpoint、admission、failed Item retry |
| LLM Simulation | Fake OpenAI、临时 HOME、请求分类/预算、零 API |
| Tool Simulation | Fake MCP、非幂等副作用计数 |
| CLI Integration | 真实 review/resume CLI 驱动 |

## 5. 边界 / 未完成

- Fake MCP 是 Controller 进程内的 remote HTTP server，独立于 OCR 子进程，但不是独立 OS 进程 + 持久化调用日志；
- Stage 2A 是 fixture repo + 固定响应，不代表真实模型/真实业务 MCP；
- 新增 `.github/workflows/harness.yml`，PR/push 时运行 `scripts/w6-harness.sh`；本次未在 GitHub runner 上实际执行；
- 没有 Capability Model、Tool Journal、生产幂等修复；
- Crash Recovery 不支持，且不应伪造 manifest 绕过 admission。

## 6. 决策

- Stage 2A：收口；
- Phase 1 实验主线：结束；
- Capability Model：不实现；
- Phase 2 Runtime 改造：不启动；
- 下一阶段：验证 CI workflow、报告归档与可复现性，不再扩展实验问题域。
