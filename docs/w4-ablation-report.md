# W4 消融报告 — OpenCodeReview 质量效能扩展

> 数据: AACR-Bench v2 前 20 条 PR（6 仓库：uv / Checkmate / browser-use / cline / react / gofr）
> 模型: DeepSeek Flash（temperature=0，已验证透传请求体）
> 协议: 单变量消融——每臂只改一个配置，其余全部锁死（budget 400k、并发 4、同二进制）
> 归档: `eval-results/w4-ablation-matrix.json`（ocr.eval-ablation/v1）

## 消融矩阵

| 臂 | Precision | Recall | F1 | 覆盖率 | tokens/PR | p50/p95 |
|---|---:|---:|---:|---:|---:|---|
| **基线**（medium, filter on, memory off） | 0.3063 | 0.3091 | 0.3077 | 0.809 | 40.0 万 | 96/166s |
| effort low | 0.2784 | 0.2455 | 0.2609 | 0.775 | 28.6 万 | 59/111s |
| effort high | 0.3070 | 0.3182 | 0.3125 | 0.787 | 43.8 万 | 125/209s |
| `--no-filter` | 0.3364 | 0.3273 | 0.3318 | 0.719 | 38.7 万 | 81/157s |
| **memory on** | **0.5079** | 0.2909 | **0.3699** | 0.809 | 41.0 万 | 88/165s |

## 三轴结论

### 1. effort：曲线在 medium 处饱和

- low 省 28% token、快 35%，代价 F1 −0.047（漏报 +7）——底部很陡；
- **high 比 medium 多花 10% token，F1 只涨 0.005**（0.3077→0.3125，在方差范围内）——三轮评审的边际收益趋零；
- 结论：**medium 是甜点**，预算敏感用 low，high 不值得默认开启。

### 2. filter：本协议下未测出净收益

- `--no-filter` 的 F1 +0.024（0.3077→0.3318），误报数完全相同（39=39），匹配数 +2；
- 但覆盖率 −0.09（no-filter 臂预算消耗模式不同导致 partial 更多），n=20 的波动足以覆盖该差异；
- 与官方博客"误报拦截率 30.09%→52.63%"**不矛盾**：官方测的是拦截率（生成后过滤），我们测端到端 F1；本子集 n=20、temp=0。如实记录，不下"过滤器无用"的结论。

### 3. memory：唯一有明确 F1 增益的干预

- **误报失败 39→19（−51%），Precision +0.20，F1 +0.062**；
- 代价：召回 −0.018（matched 34→32，净误伤 2 条，逐实例上界 5）；
- 通道归因：**content 0 命中 / location 51 命中**——内容指纹跨 run 复发 0%（prompt 注入分钟级时间戳 → 结构性非确定），位置指纹（path+行号±3+category）复发 59–65%，双通道由实测数据驱动得出；
- 负样本复述率（640 条专家驳回评论为参照）：21.6% → 14.3%。

### 4. verify：高危段收益落在 judge 噪声内，默认关闭

协议：**不重跑 review**，对基线臂已归档的 predictions 做离线 judge 回放（`ocr eval verify`），生成过程冻结，只花 judge token；阈值 ≥high，预算 20 万。

- 111 条预测中只有 **31 条 high/critical 进入复核（28%）**；
- 两次独立回放：一次撤回 1 条（TP 丢失 0、FP 移除 1，P 0.3063→0.3091，F1 +0.003），一次撤回 0 条（指标不变）——**judge 在 temp=0 下也不是逐位稳定**；
- 成本：judge token 14.0 万 / 11.4 万，约为 review token 总量的 **1.4–1.8%**（不是 30% 量级）；
- 结论：high/critical 段本身误报密度低，verify 一次回放最多移除 1 条 FP，F1 变化 0～+0.003 在 judge 抖动范围内，**默认关闭**；误报主体在 medium/low 段，若要让 verify 有量级收益必须下调阈值（成本约 3 倍），本阶段不做；
- 归档：`eval-results/abl-temp0-off.verified.json`（第二次回放）+ `eval-results/w4-verify-replay.json`（两次汇总）。

## 方法论要点（面试可讲）

1. 每臂独立报告文件，臂间中断零损失；报告内嵌 predictions，匹配器改进后可离线重算、不再烧 token；
2. 早期 A/B 被生成方差污染（matched 波动超过抑制数）——用配对逐实例分析定位污染，再以 temperature=0 + 时间戳归因修复实验设计；
3. 数据集 sha256、模型名、全部配置写入报告；oracle-stub 数字与模型数字严格分离，从不混用；
4. verify 用**离线回放**测量：冻结已归档 predictions，只重跑 judge——生成方差不会混进"撤回一条评论"的归因。

## 局限

- n=20 子集，方差可覆盖 ±0.02 量级的差异；50/200 条扩展是下一步；
- temp=0 仍有时间戳注入的残余方差，误伤归因存在 0–5 条的不确定带；
- 过滤器贡献需要拦截率口径（生成后统计）而非端到端 F1 才能对齐官方数字；
- verify 只回放了 high 阈值；medium/low 段（误报主体）未做回放，需先支持 `--verify-min-severity` 才能测。
