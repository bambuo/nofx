# NOFX 架构文档

**语言：** 中文

为希望了解 NOFX 内部实现的开发者提供的技术文档。

---

## 概述

NOFX 是一个支持加密货币和美股市场的全栈 AI 交易平台：

- **后端:** Go (Gin 框架, SQLite)
- **前端:** React/TypeScript (Vite, TailwindCSS)
- **AI 模型:** DeepSeek, Qwen, OpenAI (GPT-5.2), Claude, Gemini, Grok, Kimi
- **交易所:** Binance, Bybit, OKX, Hyperliquid, Aster, Lighter

---

## 系统架构

```
┌─────────────────────────────────────────────────────────────────────────────┐
│                              NOFX 平台                                      │
├─────────────────────────────────────────────────────────────────────────────┤
│                                                                             │
│  ┌─────────────┐  ┌─────────────────────────────────────┐│
│  │   策略      │  │           实盘交易                  ││
│  │   工作室    │  │         (自动交易员)                ││
│  └──────┬──────┘  └──────────────────┬──────────────────┘│
│         │                            │                   │
│         └────────────────────────────┘                   │
│                                    │                                        │
│                          ┌─────────▼─────────┐                              │
│                          │     核心服务      │                              │
│                          │  - 行情数据       │                              │
│                          │  - AI 模型       │                              │
│                          │  - 风险控制       │                              │
│                          └─────────┬─────────┘                              │
│                                    │                                        │
│         ┌──────────────────────────┼──────────────────────────┐            │
│         │                          │                          │            │
│  ┌──────▼──────┐         ┌─────────▼─────────┐      ┌────────▼────────┐   │
│  │   交易所    │         │      数据库       │      │    前端 UI      │   │
│  │  (CEX/DEX)  │         │    (SQLite)       │      │   (React SPA)   │   │
│  └─────────────┘         └───────────────────┘      └─────────────────┘   │
│                                                                             │
└─────────────────────────────────────────────────────────────────────────────┘
```

---

## 模块文档

### 核心模块

| 模块 | 描述 | 文档 |
|------|------|------|
| **策略工作室** | 策略配置、币种选择、数据组装、AI 提示词 | [STRATEGY_MODULE.md](STRATEGY_MODULE.md) |

### 模块概览

#### 策略模块
完整的策略配置系统，包括：
- 币种来源选择（静态列表、Hyperliquid 成交额排行 / 动态榜单 / 全市场）
- 市场数据指标（K线、EMA、MACD、RSI、ATR）
- 提示词构建（系统提示词、用户提示词、分段配置）
- AI 响应解析和决策执行
- 风险控制强制执行

**[阅读完整文档 →](STRATEGY_MODULE.md)**

---

## 项目结构

```
nofx/
├── main.go / cli.go           # 程序入口 / 本地管理子命令（reset-password 等）
├── api/                       # HTTP API (Gin)：路由、处理器、确认/限流、WS 端点
├── apidocs/                   # 中立 API 路由文档注册表（api 写入，telegram 等读取）
├── manager/                   # 交易员生命周期与内存缓存
├── service/                   # 应用用例编排（交易所账户状态、策略提示词/测试运行、手动平仓）
├── assistant/                 # NOFXi 对话助手（ADK 运行时、工具、待确认动作）
├── telegram/                  # Telegram 通道适配器（bot + agent + session）
├── trader/                    # 交易执行编排（AutoTrader、保护单、网格、持仓重建）
│   ├── <exchange>/            # 交易所适配器：binance/bybit/okx/bitget/gate/kucoin/
│   │                          #   hyperliquid/aster/lighter/indodax（实现 domain/trading 能力）
│   ├── syncloop/              # 订单同步循环统一生命周期
│   └── types/                 # 适配器共享类型
├── kernel/                    # 策略引擎：候选币种、提示词构建、决策解析、风控预检、网格决策
├── domain/                    # 纯领域核心（仅依赖 decimal 与域内包）
│   ├── trading/               # 提案/精度/状态机/能力接口（Venue 端口）
│   ├── risk/                  # 风控策略与规则管线
│   ├── grid/                  # 网格领域模型
│   └── strategy/              # 策略配置模型/纯规则/默认配置/token 估算与可执行策略规格 Spec
├── store/                     # 持久化：GORM 模型、迁移、查询（SQLite/PostgreSQL；策略配置类型由 domain/strategy 别名转发）
├── market/                    # 行情：多周期数据组装、K 线统一入口（GetKlines）、指标计算
├── provider/                  # 行情/数据源：coinank、alpaca、twelvedata、hyperliquid
├── mcp/                       # AI 模型客户端与 provider 注册（openai/deepseek/claude/gemini…）
├── crypto/                    # 传输/存储加密（RSA/AES、EncryptedString）
├── auth/                      # JWT 签发校验、令牌黑名单、bcrypt
├── security/                  # SSRF 防护 URL 校验
├── realtime/                  # WebSocket 推送 hub 与事件 sink
├── metrics/                   # 进程内运行指标注册表
├── observability/             # 横切可观测性适配器（trader 运行时观察者 → metrics/realtime/telemetry）
├── config/                    # 全局配置加载与安全校验
├── logger/                    # logrus 封装
├── telemetry/                 # 匿名使用统计
├── hook/                      # 旧式调试 Hook 全局表（待收敛）
└── web/                       # React 前端
    ├── src/pages/             # 页面组件
    ├── src/components/        # 共享组件
    └── src/lib/api.ts         # API 客户端
```

**分层依赖约定** 见 [LAYERING.md](LAYERING.md)（规则、豁免清单、PR 检查命令）；改动跨层依赖前请先阅读。

---

## 核心依赖

### 后端 (Go)

| 包 | 用途 |
|---------|---------|
| `gin-gonic/gin` | HTTP API 框架 |
| `adshao/go-binance` | Binance API 客户端 |
| `nofx/market`（基于标准库 `math`） | 技术指标计算（EMA、MACD、RSI、ATR、BOLL、唐奇安通道） |
| `golang-jwt/jwt` | JWT 认证 |

### 前端 (React)

| 包 | 用途 |
|---------|---------|
| `react` | UI 框架 |
| `recharts` | 图表可视化 |
| `swr` | 数据获取 |
| `zustand` | 状态管理 |
| `tailwindcss` | CSS 框架 |

---

## 快速链接

- [策略模块](STRATEGY_MODULE.md) - 策略如何运作
- [快速开始](../getting-started/README.md) - 部署指南
- [常见问题](../guides/faq.md) - FAQ

---

## 开发者资源

**想要贡献？**
- 阅读上方的模块文档
- 查看 [Open Issues](https://github.com/NoFxAiOS/nofx/issues)
- 加入我们的社区

**代码仓库:** https://github.com/NoFxAiOS/nofx

---

[← 返回文档首页](../README.md)
