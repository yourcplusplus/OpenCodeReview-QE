# W4 运行时诊断 — 20 个 PR 的执行轨迹

> 数据：`eval-results/abl-temp0-off.json` 对应的 20 个 baseline session（DeepSeek Flash，预算 40 万 token，并发 4）
> 工具：`ocr eval trace --report eval-results/abl-temp0-off.json`
> 归档：`eval-results/w4-runtime-trace.json`（`ocr.eval-trace/v1`）

## 总览

| 指标 | 数值 |
|---|---|
| 运行结果 | 13 complete / 7 partial / 0 failed |
| 覆盖率 | 0.8090（72 / 89 个选中文件） |
| 未覆盖文件 | 17 个，**100% 分类为 budget** |
| 工具调用 | 664 次，失败 **3 次（0.45%）** |
| 任务重试 | 15 次，全部是预算耗尽后的 round 1/2 → 2/2 |
| partial 运行 token | 43.5 万–72.1 万（配置预算 40 万，超支 9%–80%） |

## 逐运行（partial）

| 实例 | 选中/完成/失败 | tokens | 工具失败 | 重试 |
|---|---|---:|---:|---:|
| Checkmate pr2883 | 16/14/2 | 531,482 | 2 | 2 |
| browser-use pr1482 | 4/3/1 | 435,425 | 0 | 1 |
| browser-use pr857 | 8/6/2 | 468,775 | 0 | 2 |
| cline pr5524 | 18/14/4 | 536,500 | 0 | 2 |
| react pr32499 | 11/6/5 | 562,272 | 1 | 5 |
| gofr pr1325 | 3/1/2 | 721,062 | 0 | 2 |
| gofr pr1617 | 2/1/1 | 450,093 | 0 | 1 |

## 三个关键事实

1. **coverage 损失与工具失败无关**：17 个未覆盖文件全部是 `budget`，没有 timeout/provider/cancelled。3 次工具失败分别是坏正则和路径不存在，都是模型可自行修正的参数错误，且没有阻断任务。
2. **预算耗尽的任务停在收尾前**：15 个已派发任务在预算耗尽时停在 round 1/2 或 2/2，`review_item_failed` 是失败记录，不是重试计数——没有证据表明它们被重复执行；问题在于它们没走到 `task_done`/提交。
3. **并发下预算是软限制**：配置 40 万，partial 运行实际花到 43.5 万–72.1 万；原因是派发估算按 group 一次性判断（超了就跳过整组和后面所有组），而运行中只按"已花 token"检查，4 个在飞 group 可以同时越过预算。单个 group 的集中度很高：browser-use pr1482 有 **96.7%** 的 token 花在一个 group 上，其余选中文件只能失败。

## 后续尝试：预算感知调度（负结果，已回滚）

在诊断基础上实现并实测了一版"请求级预留/结算 + per-group lease"调度（`--budget-scheduler`，默认关闭）：

| 指标 | baseline | scheduler（名义 40 万） |
|---|---:|---:|
| Coverage | 0.809 | **0.472** |
| Precision | 0.3063 | 0.2530 |
| Recall | 0.3091 | 0.1909 |
| F1 | 0.3077 | **0.2176** |
| tokens/PR | 40.0 万 | 30.3 万（−24%） |
| complete/partial/failed | 13/7/0 | 11/7/**2** |

把预算提高到 baseline 的实际花费（cline pr5524 55 万）后，结果仍是 **0/18 覆盖**，而 baseline 花 53.6 万覆盖 14/18。根因不是"卡太紧"，而是请求级预留在并发 group 之间形成 **finalization 活锁**：各组都把 token 花在中间步骤上，但谁都无法预留到最后一次提交；`finalization` 预留和提前收尾必须一起设计，单独收紧预留会直接伤害覆盖。

结论：该设计未通过验证，调度代码已回滚，`ocr eval trace` 保留。更重要的工程结论是：**baseline 的"超支"实际上在买 coverage**，把 40 万当硬上限去比本身不公平；公平比较应使用相同的实际 token 花费。

## 对改造的含义

- 工具失败恢复（错误分类、自动重试、幂等）只覆盖 0.45% 的调用，**不是 coverage 的主因**，不应作为主功能。
- 预算硬约束不能只靠收紧预留：必须同时设计 finalization 优先级/提前收尾，否则会出现"花了钱但没人能提交"的活锁。
- 评估不能只看 coverage 或 token：同一实际花费下比较 coverage、专家标注召回、precision 和 partial 数。

## 复现

```bash
ocr eval trace --report eval-results/abl-temp0-off.json \
  --sessions ~/.opencodereview/sessions --json \
  -o eval-results/w4-runtime-trace.json
```
