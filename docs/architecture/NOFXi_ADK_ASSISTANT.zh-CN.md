# NOFXi ADK 对话助手

## 当前实现

当前分支使用 Google ADK for Go v2 在 NOFX HTTP 进程内运行 NOFXi 对话助手，入口是网页 `/assistant`。

```text
React /assistant
  → POST /api/assistant/chat（现有 JWT 鉴权）
  → ADK Runner + 持久化 SessionService
  → LlmAgent（OpenAI 兼容接口 / Anthropic 原生接口）
  → Go 类型化工具
  → Store / TraderManager
```

ADK 会话和事件保存在现有数据库中，由 `session/database` 自动迁移。网页重新加载或服务重启后，历史会话和待确认操作仍可恢复。

## 已提供的工具

- `list_resources`：列出当前用户的模型、交易所账户、策略和 trader，返回精确 ID 与运行状态。
- `inspect_trader`：检查单个 trader 的配置摘要、运行状态、账户摘要和持仓。
- `propose_stop_trader`：为运行中的 trader 创建停止操作预览。它不会停止 trader。

工具通过 `ctx.UserID()` 获取 ADK Session 绑定的服务端用户身份，不接受模型传入的 `user_id`，所有对象都按当前用户重新校验归属。

## 高风险操作

模型不能直接停止、启动或删除 trader，也不能平仓。停止操作分为两步：

1. 模型调用 `propose_stop_trader`，服务端生成包含 trader ID、名称、风险和过期时间的持久化预览。
2. 用户点击确认卡片后，前端调用 `POST /api/assistant/actions/:id/confirm`。后端原子占用该操作，再次验证用户归属、运行状态和有效期，然后调用 `Trader.Stop()` 并持久化状态。

操作预览默认 5 分钟过期，同一会话内同一 trader 的新预览会取代旧预览。重复确认不会再次执行。

## API 接口

- `GET /api/assistant/config`：可用模型与默认模型。
- `POST /api/assistant/chat`：发送消息，返回回复、工具轨迹和会话 ID。
- `GET /api/assistant/sessions`：当前用户的历史会话。
- `GET /api/assistant/sessions/:id`：会话消息。
- `GET /api/assistant/sessions/:id/actions`：该会话的操作预览与执行状态。
- `DELETE /api/assistant/sessions/:id`：删除会话。
- `POST /api/assistant/actions/:id/confirm`：确认并执行操作。
- `POST /api/assistant/actions/:id/cancel`：取消操作。

## 模型连接

助手复用设置页已有的 AI 模型配置，不保存第二份密钥：

- OpenAI、DeepSeek、Qwen、Gemini（兼容接口）、Grok、Kimi、MiniMax 和自定义 OpenAI 兼容地址使用 ADK Go `openaimodel` 的 Chat Completions 模式。
- Claude 使用 ADK Go `anthropicmodel` 的 Anthropic Messages 模式。

当前对话助手支持的写操作只有“确认后停止 trader”。创建、编辑、删除、启动 trader 及下单不在这一版的工具集合内；后续工具应继续使用类型化参数，并沿用“模型生成预览、后端确认执行”的边界。
