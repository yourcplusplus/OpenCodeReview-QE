# W5 Runtime Phase 0/1 — 并发安全验证与 Tool Runtime 契约

> 阶段 0 只做测试/分析，不改生产代码；阶段 1 只给接口和依赖关系，不实现并行调度。
> 探针：`internal/session/concurrency_probe_test.go`（默认 skip，`OCR_RUNTIME_PROBE=1` 才跑）。

## Phase 0：现有链路的并发安全结论

### 探针结果

```
OCR_RUNTIME_PROBE=1 go test ./internal/session -run TestConcurrentAddToolResultProbe -count=20
```

500 个 goroutine 并发调用同一个 `TaskRecord.AddToolResult`：

```
lost tool results: got 329, want 500
lost tool results: got 338, want 500
lost tool results: got 314, want 500
```

`TaskRecord.ToolResults` 是无锁 `append`；并发执行会丢结果。即使不用 `-race`，丢更新已经可复现。

### 逐项检查

| 组件 | 并发安全 | 说明 |
|---|---|---|
| `TaskRecord.AddToolResult` | **否** | `ToolResults` 无锁 append；`parentUuid`/JSONL 顺序也会乱 |
| `FileSession` | 是 | `mu` 保护 `TaskRecords`/`AppendTaskRecord` |
| `jsonlWriter` | 写入安全 | `mu` 保护写入；但并发调用时记录顺序非确定 |
| `CommentCollector` | 是 | `mu` 保护 `Add`/`Comments` |
| `toolFailureStreak` | 锁安全 | `mu` 保护计数；但“连续失败”在并发 batch 下语义未定义 |
| 成功工具耗时 | **缺失** | `AddToolResult` 调 `addToolResult(..., true, 0)`，成功路径 duration 恒为 0 |
| `llmloop` | 依赖 session | loop 已经重度使用 `session` 写每轮 request/response；不要为了 Runtime 把它去 session 化 |

### 结论

**不能把 `executeToolCall` 直接并发调用。** 当前 `ToolExecutor` 签名把执行和记录绑在一起：

```
llmloop.ToolExecutor(ctx, taskKey, call, *session.TaskRecord, thinking) ToolOutcome
  → reviewtask.executeToolCall
      → 参数解析 / code_comment / failure streak / telemetry / rec.AddToolResult
```

并行化的前提是 **execute / record 分离**，或者给 `TaskRecord` 加锁并接受 session 顺序非确定（不推荐，审计/回放会乱）。

## Phase 1：Tool Runtime 契约（session-free）

### 分层

```
internal/toolruntime          // session-free
  Call / Effect / Outcome
  BatchExecutor（有界并发、原序回填、取消）
  不 import session / reviewtask

reviewtask adapter            // 业务层
  Effect 声明（包含 task_done / code_comment）
  只读工具 execute（参数解析 + Provider.Execute，不写 session）
  业务错误 → Outcome.Err
  不负责 session 写入

llmloop orchestration         // 现有 loop，保留 session
  判断本 turn 是否全只读 → 走 batch / 否则走现有串行路径
  按原序写 Tool Result / session / telemetry
  副作用与 terminal 调用继续走 executeToolCall
```

### 最小类型

```go
package toolruntime

type Effect int

const (
    ReadOnly Effect = iota
    SideEffect
    Terminal
)

type Call struct {
    ID        string
    Name      string
    Arguments string
}

type Action int

const (
    Continue Action = iota
    Complete
    Fail
)

type Outcome struct {
    CallID   string
    Content  string // 模型可见文本；错误也是字符串
    Err      error  // 内部状态，不直接序列化给模型
    Action   Action
    Duration time.Duration
}

type Config struct {
    MaxConcurrency int // 默认 4；同时受底层 git 进程上限约束
}

type BatchExecutor struct {
    Config Config
}

// Execute only receives calls the caller has classified as ReadOnly.
// It preserves input order; one failure does not discard other outcomes.
func (e *BatchExecutor) Execute(
    ctx context.Context,
    calls []Call,
    exec func(context.Context, Call) Outcome,
) []Outcome
```

### 副作用 / terminal 兼容路径

- `code_comment`：`Effect=SideEffect`，**本 turn 只要出现它，整轮走现有串行 `executeToolCall`**；batch 不接收。
- `task_done`：`Effect=Terminal`，在 `reviewtask.executeToolCall` 里本来就在 Provider 查找之前特殊处理；同样整轮串行，保持 `Complete`/`Fail` 语义。
- 只读：`file_read`、`file_read_diff`、`code_search`、`file_find`；必须由业务层显式声明，不能在 runtime 里硬编码名字。

### 串行 vs 并行等价性测试设计

| 用例 | 断言 |
|---|---|
| 纯只读 2–4 个 call | Call ID、Content、顺序、Action 与串行完全一致 |
| 部分失败 | 失败 call 返回 error 内容；其他 call 结果保留；`hasValidResult` 与串行一致 |
| 副作用/terminal | 整轮串行；`code_comment` 顺序、`task_done` Complete/Fail 不变 |
| 并发上限 | in-flight 峰值 ≤ MaxConcurrency；git 子进程数 ≤ `max-git-procs` |
| 取消 | 父 ctx 取消后 batch 及时返回；mock provider 的 done channel 确认底层退出 |
| 超时 | 单 call timeout 只影响该 call；其他 call 继续 |
| session 顺序 | `ToolResults` 顺序与输入 call 顺序一致；JSONL 记录数一致 |
| failure streak | batch 内的失败按 recorder 顺序更新；跨轮语义与串行一致 |
| 资源 | 无 goroutine 泄漏（前后 `runtime.NumGoroutine`） |

### 未决问题（阶段 1 评审）

1. `Effect` 放在 `tool.Provider` 接口里，还是 `reviewtask` 的 map？接口更显式，但所有 Provider 都要改；map 更轻，但新工具容易漏。
2. `Outcome.Action` 与 `llmloop.ToolOutcome.Action` 的映射；是否复用 `llmloop` 类型（会让 runtime 依赖 loop）。
3. `failureStreak` 在 batch 内如何定义“连续”：按 recorder 顺序，还是 batch 结束统一更新？
4. 成功工具 duration 需要 `AddToolResultWithDuration`；这是阶段 3 的前置，否则无法量化延迟收益。
5. `code_search` 的 git 子进程上限是全局 `gitcmd` limiter；batch 并发 4 是否会造成排队/饥饿，需要压测。
6. 如果 `executeToolCall` 拆分成本过高，是否接受“只在 reviewtask 内并行 provider 执行、session 主 goroutine 记录”的退路？这条退路会牺牲 Runtime 的通用性，作为 fallback 报告，不默认采用。

## 建议

阶段 0 的结论是**必须先拆 execute/record，再做并行**；阶段 1 的契约按上表评审。通过后再进入阶段 2 实现有界并行，不要先改 loop。
