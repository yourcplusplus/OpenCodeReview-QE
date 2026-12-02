# W6 P1-B Stage 2 Gate — 中断 Session 不可 Resume

> 状态：Stage 2 按原定义不可执行；未搭 Fake OpenAI/MCP 重跑矩阵。
> 报告：`eval-results/w6-phase1-p1b-stage2-gate.json`
> 范围：真实 CLI `ocr review --resume`，没有修改生产代码。

## 1. 问题

Stage 2 原计划用 A2 的 R0_C0、R1_C0 Session（进程被 SIGKILL 后留下）作为 `--resume` 输入，验证未完成 Group 是否重跑、E 是否重复。

在实现 Fake OpenAI/MCP 前，先验证这条输入能否通过 CLI 的 Resume admission。

## 2. 两个对照

### A. 中断 Session（SIGKILL 后无 session_end/manifest）

- 取真实 completed session，截断到 `session_end` 之前，得到“进程中断”状态；
- 在同一个重建 checkout 上运行：

```bash
ocr review --repo <checkout> --from <base> --to <head> \
  --resume interrupted --format json --audience agent
```

结果：

```text
Error: resume session "..." was interrupted before it closed, so it never
recorded a run manifest and its input identity cannot be verified;
start a new review instead of resuming
EXIT=1
```

**结论：中断 Session 在 admission 阶段被拒绝，不会进入 `applyResume`，也不会重跑 Group。**

### B. 干净关闭的 partial Session（有 session_end/manifest）

- 取 baseline partial session `34268b89-2743-4ac6-9777-16abb739558d`（cline pr5524）；
- 重建原 checkout；
- 用 fake LLM endpoint（不可达）运行真实 CLI `--resume`。

观察：新 Session `5b003645-5604-4000-a765-da9dcdb591c6` 被创建，`session_start.resumedFrom = 34268b89-...`，说明 **admission 通过**；随后因为 fake endpoint 不可达，运行在 LLM 请求处等待，被超时终止。

**结论：只有 cleanly closed（有 session_end + manifest）的 Session 可 Resume；未完成但干净关闭的 partial/failed 项会进入真实 Resume 执行路径。**

## 3. 对 Stage 2 的影响

- A2 的 R0_C0 / R1_C0 是 **进程 kill 后**的 Session，没有 session_end/manifest；
- 因此它们不能作为 `--resume` 输入，Stage 2 原计划“验证崩溃后重跑”在真实 CLI 路径上不可执行；
- 这不是测试 Harness 的能力缺口，而是上游 Resume 合同：
  - `ResumeState.validateInputIdentity` 在 `Manifest == nil && !Closed` 时直接拒绝；
  - 设计目标是“只恢复输入身份可验证的干净关闭 Session”，不是 crash recovery；
- 若要支持 crash recovery，需要产品/上游变更（例如运行中持久化 manifest/identity，或提供接受未验证输入的 force-resume），这不是当前测试 Harness 能完成的。

## 4. 当前结论

- Stage 1（C=done 复用）仍然有效；
- Stage 2 原定义 **blocked by upstream resume contract**；
- Phase 2 不启动：这里证明的是“crash recovery 不是当前产品能力”，不是“恢复逻辑有 bug”；
- 不应为了跑 Stage 2 修改生产语义或伪造 manifest。

## 5. 可选后续

如果继续，建议把 Stage 2 改成 **clean partial/failed resume**：

1. 用 baseline 的 partial/failed Session（有 manifest、`review_item_failed`、无 `review_item_done`）作为输入；
2. Fake OpenAI 控制重跑响应；
3. 独立 Fake MCP 非幂等计数器；
4. 观察失败项重跑是否重复 E、comments/manifest 是否一致。

这条路径是上游真实支持的 Resume 语义；它验证的是“干净关闭后失败项重跑”，不是“进程崩溃恢复”。

如果目标必须是 crash recovery，则应停止测试线，先做产品设计变更评估。
