# W5 Runtime — 只读工具并行回放（2026-12-02）

> 数据：`eval-results/w4-runtime-trace.json` 对应的 20 个 baseline session。
> 产物：`eval-results/w5-runtime-replay.json`（`ocr.eval-tool-replay/v1`）。
> 工具：`ocr eval tool-replay`。不调用 LLM，不消耗 API。

## 1. 预登记协议（先于结果）

运行前固定的门槛：

| 维度 | 门槛 |
|---|---|
| 覆盖率 | 245/245 个纯只读批次、506/506 个批次调用完整配对；不足即 `INCONCLUSIVE` |
| 正确性 | 0 丢失、0 重复、0 内容差异、0 顺序差异；预期失败原样复现 |
| P50 延迟 | `median_i(1 - par_i/serial_i) ≥ 20%` |
| P90 不退化 | `p90_i(par_i/serial_i) ≤ 1.05` |
| 累计关键路径 | `1 - median_r(Σpar_i,r)/median_r(Σserial_i,r) ≥ 15%` |
| Envelope | 并行后的工具总耗时不得比串行差超过 5% |
| 资源 | git 子进程峰值 ≤ `--max-git-procs`（16）；无 goroutine 泄漏 |
| 静态检查 | `go test -race ./internal/session ./internal/reviewtask ./internal/eval` 通过 |
| 候选 | 选择达到上述门槛的最低并发度；2 不达标而 4 达标时选 4，不预设淘汰 4 |

工具耗时占比 `R = 只读工具环境关键路径 / 原 review 总耗时` 是本次新增的**价值判断指标**，不是预登记的工程门槛。它回答“即使工具变快，端到端是否值得做 Runtime”。

## 2. 数据口径

| 口径 | 轮次 | 调用 |
|---|---:|---:|
| 多工具轮次总数 | 247 | 510 |
| 纯只读多工具批次 | **245** | **506** |
| 混合轮次（串行） | 2 | 4 |
| 纯只读单工具轮次 | 117 | 117 |
| 纯只读合计（用于 envelope/R） | 362 | **623** |

两个混合轮次：

1. `code_search + file_search`：`file_search` 不是注册工具，`executeToolCall` 直接返回 `NotAvailableMsg`，不写 tool_call 记录；
2. `code_comment + task_done`：`task_done` 是 terminal，不经过 Provider，不产生 tool result。

因此 510 不能字面作为并行回放的分母；可并行、可重放的只读调用是 506。另有 117 个单工具只读轮次，不参与 micro 对比，但进入 envelope/R。

回放中保留了 43/664 的重复调用，没有做去重。

## 3. 方法

### 3.1 提取

直接读取 20 个 session JSONL：

- `llm_response.tool_calls` 建立待配对调用队列（按 `filePath` 分组）；
- 后续 `tool_call` 记录按名称 + 原始参数匹配，挂回对应调用；
- 只保留 `file_read / code_search / file_find / file_read_diff` 全部只读且结果齐全的轮次；
- `code_comment / task_done / file_search` 等混合轮次标记为串行，不进入并行对比。

提取覆盖率：`pairing_errors=0`、`missing_results=0`、`excluded_batches=0`。

### 3.2 Checkout 与 Provider

- 复用 `internal/eval/prepare.go` 的 `Preparer`，从 `~/.cache/opencodereview/eval/repos` 重建每个 PR 的 head checkout；20 个 base/head commit 均已验证存在，无网络请求。
- Provider 复用生产构造路径 `tool.RegisterReadOnlyProviders`（`internal/tool/definitions.go`），它与 `review_cmd.go` 的 `buildToolRegistryWithCodeAccess` 共用同一套 `FileReader`、`CodeAccess` 和 `DiffMap` 装配。
- `file_read_diff` 的 `DiffMap` 由 `diff.NewProvider(checkout, base, head).GetDiff` 重建，路径规则与 `agent.injectDiffMap` 一致。
- 计时只包住 `Provider.Execute`，不含 checkout、diff 构建、结果比较和 session 写入。

### 3.3 计时

- 每个 batch、每种模式先做 1 次不计时预热；正式重复 5 次。
- 每个 batch、每次重复随机化 `serial / 2 / 4` 的顺序（固定 seed=42），避免 page cache 只偏袒某一臂。
- 每个 batch 取 5 次中位数；serial 与 parallel 是同一 checkout、同一调用的配对样本。
- 记录每次调用的排队等待（parallel 下从 dispatch 到获得执行槽）和实际执行时间；batch 关键路径从 dispatch 到最后一个结果返回。
- 累计关键路径：每次重复先对所有 batch 求和，再对 5 次重复的中位数求改善。

### 3.4 Envelope

- 以 `filePath` 为 group key；group 内轮次按 session 顺序串行；
- 外层 worker 数固定为 baseline 的 4（不足 4 个 group 时取 group 数）；
- 对 362 个纯只读轮次、623 个调用重放 serial / 2 / 4，每种模式重复 3 次取中位数；
- 这是“去掉 LLM 等待后的工具关键路径”估计，不是端到端 review 时间。

### 3.5 资源与泄漏

- 所有 git 调用共享一个 `gitcmd.New(16)`；
- Linux 下用 `/proc/self/task/*/children` 每 2ms 采样直接 `git` 子进程数；
- goroutine 前后差在 5s 内收敛；batch 执行使用 `WaitGroup`，取消测试验证会退出；
- 每个实例前后 `git status` 不变，无残留 worktree/index.lock。

## 4. 结果

### 4.1 正确性

| 指标 | 结果 |
|---|---:|
| 批次调用 | 506 expected / 506 observed / 506 matched |
| 只读调用（含单工具） | 623 / 623 / 623 |
| 缺失 / 多余 | 0 / 0 |
| 内容不一致 | 0 |
| 顺序不一致 | 0 |
| 意外错误 | 0 |
| 预期失败 | 3 个（含批次内 2 个）全部原样复现 |

### 4.2 延迟（245 个批次，5 次中位数）

| 指标 | serial vs 2 | serial vs 4 |
|---|---:|---:|
| P50 改善 | **36.56%** | 37.17% |
| P90 延迟比 | **0.9304** | 0.9394 |
| 累计关键路径 | **5.784s → 3.938s（−31.91%）** | 5.784s → 3.866s（−33.17%） |
| 回退批次 | 6/245 | 6/245 |
| 最大单批回退 | 7.31% | 6.32% |

### 4.3 Envelope 与端到端占比

| 指标 | serial | 2 | 4 |
|---|---:|---:|---:|
| 工具关键路径 | 5.043s | 3.566s | 3.595s |
| 加速比 | — | **1.414×** | 1.403× |
| 理论整体加速 `1/((1−R)+R/S)` | — | **1.00079（+0.079%）** | 1.00078（+0.078%） |

- `R = 只读工具关键路径 / 原 review 总耗时 = 0.2708%`；逐 PR 中位数 **0.1749%**，最大 **1.90%**（facebook/react PR33059）。
- 20 个 PR 中 16 个 `R < 0.5%`，18 个 `R < 1%`，全部 `< 2%`。
- git 子进程峰值 **11 / 16**；goroutine 前后差 **0**；envelope 结果全部逐字节一致。

## 5. 结论

**预登记工程门槛：GO，选择并发 2。** 245/245 批次、506/506 调用、623/623 只读调用全部一致；P50 +36.6%、P90 ratio 0.930、累计 −31.9%；envelope 加速 1.414×，资源与泄漏检查通过。

**价值判断：不建议把 Runtime 作为端到端提速或简历主成果。** 只读工具只占原 review 总耗时的 0.27%；即使工具部分加速 41%，理论上限也只有 **+0.08%** 的端到端改善。这与 HANDOFF 中的预设一致：若批次延迟改善但完整 PR 审查时间改善很小，只能定位为“Tool Batch 延迟优化”，不能包装成端到端收益。

因此建议停在 Step 2：

- 保留 Step 1 的成功工具耗时遥测；
- 保留 `ocr eval tool-replay` 和本报告作为可复现证据；
- 不写 `internal/toolruntime`，不写 Runtime 简历 bullet；
- 如果仍要做，只能作为“工具级并发调度”的工程练习，简历必须明确写“工具执行延迟 −32%”，不能写“PR review 提速”。

## 6. 局限

1. **warm cache**：回放使用本地 repo cache，page cache 是热的；原始 20 PR 运行的 git 读取可能更冷。但 0.27% 与 100% 差距过大，冷缓存不会改变“端到端收益很小”的结论。
2. **envelope 无 LLM 等待**：它是工具关键路径估计，不是完整 review wall-clock；R 因此是“可优化只读工具”的占比，不含 `code_comment` 的 LLM re-location 和 terminal 调用。后者本来也不能并行。
3. **样本**：20 PR、245 个批次，90/245 是 code_search+code_search；结论只覆盖这 20 个 PR 的只读工具组合。
4. **race**：本机无系统 gcc、`CGO_ENABLED=0`；使用本地提取的 Ubuntu 24.04 gcc 13.3 工具链运行了 `-race`，命令记录在报告 `config.race_note`。这是单元/包级 race 检查，不是整个 2 分钟回放以 race 模式运行。
5. **P90 仍有 6 个回退批次**（最大 7.3%），但 P90 ratio 0.930 满足预登记阈值；回退主要来自极短的 `file_read` 批次，调度开销占比高。

## 7. 复现

```bash
cd ~/projects/opencodereview-quality

# 覆盖率检查（不 prepare checkout）
go run ./cmd/opencodereview eval tool-replay \
  --trace eval-results/w4-runtime-trace.json --extract-only

# 全量回放（无 API）
go run ./cmd/opencodereview eval tool-replay \
  --trace eval-results/w4-runtime-trace.json \
  --repeat 5 --warmup 1 --batch-concurrency 1,2,4 \
  --envelope --envelope-repeat 3 \
  --race-tested \
  --race-note "CGO_ENABLED=1 CC=<gcc wrapper>; go test -race ./internal/session ./internal/reviewtask ./internal/eval passed" \
  -o eval-results/w5-runtime-replay.json
```

报告中的 `config.race_note` 记录了本次实际使用的本地工具链路径；有系统 gcc 的环境直接 `CGO_ENABLED=1 go test -race ...` 即可。
