# W6 Phase 1 P1-B Spike — 真实 CLI Resume 可行性

> 状态：最小 Spike 通过（仅 C=done 复用控制组）；R=0/C=absent、R=1/C=absent 重跑场景未测。
> 报告：`eval-results/w6-phase1-p1b-spike.json`
> 范围：`resume_scope: cli`、`tool_scope: builtin_none`、`scenario: C_done_reuse`

## 1. 目标

先只验证一条链：

```text
真实 ocr review --resume CLI
  → 加载原 Session
  → 进入 applyResume
  → 已完成 item 被复用
```

不铺完整故障矩阵；不接 MCP；不修改生产代码。

## 2. 方法

- 选一个已完成真实 Session：`c54e913c-d993-4a54-b824-72902a1b7d99`（uv pr11088）。
- 从 repo cache 重建原 `cwd`：
  `/tmp/ocr-eval-3314756612/instance-955770570`。
- 用当前源码构建 `/tmp/ocr-w6`。
- 运行真实 CLI：

```bash
OCR_LLM_URL=http://127.0.0.1:1/v1 \
OCR_LLM_TOKEN=fake OCR_LLM_MODEL=fake OCR_LLM_PROTOCOL=openai \
/tmp/ocr-w6 review \
  --repo /tmp/ocr-eval-3314756612/instance-955770570 \
  --from 1fae8dbf1789717f45e82ea290c1c99642d05139 \
  --to ed57db2b34c2a7a955b2dc76583dce7ace02e628 \
  --resume c54e913c-d993-4a54-b824-72902a1b7d99 \
  --format json --audience agent
```

Fake endpoint 指向不可达的 `127.0.0.1:1`：如果 Resume 触发任何 LLM 请求，命令会失败；成功即证明控制组没有 LLM 调用。

## 3. 结果

| 指标 | 结果 |
|---|---|
| CLI exit | 0 |
| terminal_state | complete |
| selected | 3 |
| reused | **3** |
| completed | 0 |
| parent_run_id | `c54e913c-...` |
| elapsed_ms | 19 |
| 新 Session `review_item_reused` | 3 条，sourceSessionId 均为旧 Session |
| `session_start.resumedFrom` | `c54e913c-...` |
| LLM 请求 | **0**（fake endpoint 不可达，未报错） |

新 Session：`a91ff690-e2b6-4467-81a6-80ffb5c0e223`。

这证明：

- 执行的是真实 CLI 入口，不是直接调用内部函数；
- 新进程加载了原 Session；
- 进入了真实 `applyResume` 路径（产出 `review_item_reused` 和 manifest `reused`）；
- C=done 控制组没有重复调用 LLM/工具。

## 4. 未证明

- R=0/C=absent 时 Resume 是否重跑 Group、E 是否重复；
- R=1/C=absent 时是否重跑、是否重复已有副作用；
- fake OpenAI endpoint 下的重跑响应控制；
- 独立 Fake MCP + 非幂等测试工具；
- Resume 前后 comments/manifest/Tool Results 的业务一致性；
- 频率边界：真实 Review 中多常出现足以触发 bufio 直写的大结果。

## 5. 下一步

按用户定的 P1-B 最小架构继续：

1. Fake OpenAI endpoint：控制重跑时的 LLM 响应序列；
2. Fake MCP：独立进程，非幂等计数器，OCR SIGKILL 后仍存活；
3. 用 A2 的 R=0/C=absent 和 R=1/C=absent Session 作为 Resume 输入；
4. 比较 Resume 前后的 E/R/C、comments、ToolResults、manifest；
5. 只有出现“重复用户可见副作用”或“自然 R0_C1 导致业务结果缺失”才进入 Phase 2。

当前 Phase 2 不启动。
