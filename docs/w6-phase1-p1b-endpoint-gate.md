# W6 P1-B Endpoint Safety Gate

> 状态：PASS；Stage 2A 的零 API 前置条件成立。
> 代码：`internal/agentreplay/endpoint_gate_test.go`
> 报告：`eval-results/w6-phase1-p1b-endpoint-gate.json`
> 复现：`OCR_W6_ENDPOINT_GATE=1 go test ./internal/agentreplay -run TestW6EndpointSafetyGate -v -count=1`

## 1. 目标

fail-closed 地证明：**真实 OCR CLI 自己使用本地 Fake OpenAI，而不是用户配置的真实 DeepSeek。**

仅用 curl 命中 server 不算；必须由 CLI 发起请求。

## 2. 实现

- 临时 HOME，避免读取真实 `~/.opencodereview/config.json` 和 DeepSeek 凭据；
- 临时 config：

```json
{
  "provider": "fake-gate",
  "model": "fake-model",
  "custom_providers": {
    "fake-gate": {
      "url": "http://127.0.0.1:<port>",
      "protocol": "openai",
      "api_key": "fake-key",
      "model": "fake-model"
    }
  }
}
```

- 启动本地 `httptest` Fake OpenAI；记录命中次数；
- 用当前源码构建 OCR，执行真实 `ocr llm test`；
- Fake server 第一轮返回 `ocr_selftest` tool call，第二轮返回文本；
- Gate 断言：
  - CLI exit 0；
  - Fake server hit > 0；
  - 输出不含 `deepseek`；
  - 未命中即 fail-closed。

## 3. 结果

```text
endpoint safety gate passed: 2 fake endpoint hit(s)
```

- CLI 自己命中本地 server 2 次（tool call 轮 + 工具结果后的第二轮）；
- 没有真实 DeepSeek 请求；
- 没有改生产代码。

## 4. 证明范围

证明：

- 临时 HOME + custom provider 配置能隔离真实凭据；
- 真实 CLI 会使用 localhost Fake OpenAI；
- `ocr llm test` 的 tool-call round trip 完整；
- 没有命中时 Gate 会失败。

尚未证明：

- `ocr review` / `--resume` 的每次请求都被 Fake OpenAI 接管（需要 Stage 2A 的 review server 命中计数）；
- Fake MCP 的独立进程与持久化副作用计数；
- failed Item Resume 是否重复执行 Tool Call。

## 5. 下一步 Stage 2A

在 Gate 通过的前提下：

1. 用同一临时 HOME/provider 配置跑真实 `ocr review`，Fake OpenAI 返回预设 `test_side_effect` MCP tool call；
2. Fake MCP 作为独立进程，持久化 E 计数；
3. 第一次执行自然形成 cleanly closed `review_item_failed`；
4. 真实 CLI `--resume`，观察 failed Item 是否再次调用 Fake MCP；
5. 比较 E=1 vs E=2，并检查 comments/manifest/ToolResults。

不再直接跑真实 API；所有 review/resume 请求必须由 Fake OpenAI 命中计数验证。
