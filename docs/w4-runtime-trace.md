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
2. **预算耗尽的子任务被重试**：15 个任务在预算耗尽后仍跑了第二轮（round 1/2 → 2/2），这部分 token 不可能换来完成，是纯浪费。
3. **并发下预算是软限制**：配置 40 万，partial 运行实际花到 43.5 万–72.1 万；原因是派发估算按 group 一次性判断（超了就跳过整组和后面所有组），而运行中只按"已花 token"检查，4 个在飞 group 可以同时越过预算。单个 group 的集中度很高：browser-use pr1482 有 **96.7%** 的 token 花在一个 group 上，其余选中文件只能失败。

## 对改造的含义

- 工具失败恢复（错误分类、自动重试、幂等）只覆盖 0.45% 的调用，**不是 coverage 的主因**，不应作为主功能。
- 真正的杠杆是**预算感知调度**：请求级预留/结算（把并发超支关进预留额度内）、group 保底额度（防止一个 group 吃光预算）、预算耗尽后的 finalization 预留与 `capped` 终态（不再重试已耗尽的任务）。
- 评估不能只看 coverage：同一预算下覆盖更多文件，同时要看专家标注的召回、precision、实际 token 与 partial 数。

## 复现

```bash
ocr eval trace --report eval-results/abl-temp0-off.json \
  --sessions ~/.opencodereview/sessions --json \
  -o eval-results/w4-runtime-trace.json
```
