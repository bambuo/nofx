# 分层依赖约定（Layering Rules）

本文定义 NOFX 后端各层的职责边界、允许的依赖方向、评审检查清单，以及当前已登记的过渡期豁免。
整体模块概览见 [README.md](README.md)；改代码或评审 PR 时以本文为准。

## 一、分层总览

```
                 ┌───────────────────────────────────────────────┐
 入口/接口层      │ main/cli · api(HTTP) · telegram(渠道)         │
                 │ assistant(NOFXi 对话)                         │
                 └───────────────────────┬───────────────────────┘
                                         │ 单向依赖（只许向下）
                 ┌───────────────────────▼───────────────────────┐
 编排层           │ manager(交易员生命周期/缓存)                  │
                 │ service(应用用例编排，如账户状态探测)         │
                 └───────────────────────┬───────────────────────┘
                                         │
                 ┌───────────────────────▼───────────────────────┐
 交易/决策层      │ trader(执行编排) · trader/<exchange>(适配器)  │
                 │ kernel(策略引擎/提示词/决策解析/风控预检)     │
                 └───────────────────────┬───────────────────────┘
                                         │
                 ┌───────────────────────▼───────────────────────┐
 领域核心         │ domain/trading · domain/risk                 │
 （纯 Go，无 IO） │ domain/grid · domain/strategy                │
                 └───────────────────────┬───────────────────────┘
                                         │
                 ┌───────────────────────▼───────────────────────┐
 基础设施/适配    │ store(持久化) · market(行情) · provider(数据源)│
 与横切关注点     │ mcp(AI 客户端) · crypto/auth/security         │
                 │ realtime · metrics · logger · config · ...   │
                 └───────────────────────────────────────────────┘
```

## 二、依赖方向硬规则（PR 评审必查）

| # | 规则 | 说明 | 检查命令（期望结果） |
|---|---|---|---|
| 1 | `domain/*` 只依赖标准库、纯计算库（`shopspring/decimal`）与域内包 | 领域模型不得感知数据库、HTTP、日志、交易所 | `go list -f '{{join .Imports "\n"}}' ./domain/... \| grep '^nofx' \| grep -v '^nofx/domain'` 为空 |
| 2 | 交易所适配器 `trader/<exchange>` 只实现 `domain/trading` 能力接口 | 不得反向依赖 `api`/`kernel`/`assistant`；交易所特有 I/O 不外泄到 domain | `go list -f '{{join .Deps "\n"}}' ./trader/binance/... \| grep -E '^nofx/(api\|kernel)$'` 为空 |
| 3 | `store` 只做模型/迁移/查询，不新增业务规则 | 交易会计、统计、策略规则应放 `domain/*`；`store` 不得依赖上层 | `go list -f '{{join .Deps "\n"}}' ./store \| grep -E '^nofx/(api\|trader\|kernel\|manager)$'` 为空 |
| 4 | `api` 不直接依赖具体交易所适配器 / 行情供应商 | 外部数据走 `market`/`mcp` 封装，交易员操作走 `manager`/`service`/`trader` 接口 | `go list -f '{{join .Imports "\n"}}' ./api \| grep -E '^nofx/(provider\|trader/)'` 为空 |
| 4b | 新业务编排下沉到 `service`/`manager` | `api` handler 只做参数校验与响应；不要新增直接构造适配器或外部数据流程的 handler 逻辑 | 新用例优先放 `service` 包并补单测 |
| 5 | 渠道适配器不得依赖 `api` | 共享文档/契约放中立包（如 `apidocs`） | `go list -f '{{join .Deps "\n"}}' ./telegram/... \| grep '^nofx/api$'` 为空 |
| 6 | 横切包只被上层依赖 | `config/auth/crypto/logger/security/realtime/metrics` 不得反向依赖业务包（`api/trader/kernel/manager`） | `go list -f '{{join .Deps "\n"}}' ./config ./auth ./crypto ./logger ./security ./realtime ./metrics \| grep -E '^nofx/(api\|trader\|kernel\|manager)$'` 为空 |
| 7 | 外部依赖必须经可注入缝 | 行情：`kernel.StrategyEngine.SetMarketDataFetcher`、`service.StrategyPromptService.SetMarketDataFetcher`；候选币种：`strategy.CoinUniverse`（`kernel.SetDefaultCoinUniverse` / `SetCoinUniverse` 注入）；运行时可观测性：`trader/types.RuntimeObserver`（`trader.SetDefaultObserver` / 实例 `SetObserver`，`main` 安装 `observability.NewRuntimeObserver()`）；执行场所：`domain/trading` 能力接口；AI：`mcp.AIClient`；推送：`realtime.SetSink`；指标：`metrics.Registry`；路由文档：`apidocs` | 新代码须提供可注入接口/构造参数，便于单测与负载 harness |

## 三、已登记豁免（历史遗留，改动时不得扩大）

| 现状 | 原因/位置 | 收敛方向 |
|---|---|---|
| 全局单例：`config.Get()`、`logger.Log`、`auth.JWTSecret`、`crypto` 全局服务、`hook` 全局表 | 历史实现，测试需串行或重置 | 新代码优先构造函数注入，全局状态加锁并标注生命周期 |
| `telegram` 包当前无入口引用 | `telegram.Start` 未被 main/其他包调用（通道能力整体处于未接线状态） | 决定接线或清理；接线时按本约定保持不依赖 `api` |

### 已收敛记录

- `api/handler_klines.go` 的 4 家 K 线取数编排已下沉到 `market.GetKlines`（handler 只做参数解析与响应）。
- `api/handler_klines.go` 的 `handleSymbols` 已下沉到 `market.ListSymbols`（Hyperliquid 分类/展示元数据一并迁入 market），`api` 不再直接 import `provider/*`。
- `telegram → api` 已解除：路由文档注册表移至中立包 `apidocs`（`api` 写入、`telegram` 读取）。
- `kernel → provider/hyperliquid` 已解除：候选币种发现经 `domain/strategy.CoinUniverse` 端口注入，`provider/hyperliquid.NewCoinUniverse()` 在 `main` 装配层安装为默认实现；`FetchMarketData` 同步支持 `MarketDataFetcher` 注入缝。
- `config → mcp / telemetry` 已解除：`config` 只负责加载与校验配置；遥测初始化与 AI token 用量回调注册移到 `main.go` 装配层。
- 新增薄 `service` 包：交易所账户状态探测（`service.ExchangeAccountStateService`）从 `api/exchange_account_state.go` 迁入，`api` 不再直接依赖 `trader/<exchange>` 适配器；`BuildExchangeProbeTrader`/`AccountAssetForExchange` 作为 service 能力供其他 handler 复用。
- `api → kernel / mcp` 已解除：策略提示词预览与测试运行下沉到 `service.StrategyPromptService`（`api/strategy.go` 只做参数绑定与响应；行情取数提供 `SetMarketDataFetcher` 注入缝，AI 错误仍内嵌在结果字段以保持响应契约）。
- `store → realtime` 已解除：`store` 只做持久化；净值快照与决策记录落库后的实时事件改由 `trader` 在写库成功后发射（`trader/realtime_emit_test.go` 锁定）。
- `api → trader` 已解除：一键平仓（合约市价平仓、现货卖出回退、手动平仓后同步重试与回填记录）下沉到 `service.PositionCloseService`，错误以类型化 `ClosePositionError` 映射 HTTP 响应；`service.SyncOrdersFromExchange` 供持仓历史等 handler 复用。`api` 仅经 `manager`/`service` 操作交易员，并保留对 `market` 统一行情门面（`GetKlines`/`ListSymbols`/`Normalize`）的访问。
- `trader → metrics/realtime/telemetry` 已解除：交易执行路径（`AutoTrader`、`ExchangeClient`、`syncloop` 及全部交易所适配器）只依赖 `trader/types.RuntimeObserver` 端口；`observability.NewRuntimeObserver()` 在 `main` 安装为默认适配器（实例可通过 `SetObserver` 覆盖）。订单同步循环通过 context 携带观察者，无需在适配器间传递额外依赖。
- `kernel → store` 已解除：策略配置模型与纯规则（类型、`ClampLimits`/`NormalizeProductSchema`、`MergeStrategyConfig`、默认配置、token 估算与上下文上限、`Compile`/`RiskInput`）迁入 `domain/strategy`；`store` 通过类型别名/函数转发保持向后兼容，自身只保留持久化与查询；`kernel`（含测试）只依赖 `domain/strategy`。

## 四、新增代码检查清单（PR 评审）

- [ ] 新增/修改的 import 是否违反第二节规则？可用表中命令自查
- [ ] 领域规则是否写进了 `api/` 或 `store/`？应落在 `domain/*`
- [ ] 新外部 I/O（行情 / 交易所 / AI / HTTP）是否经接口或注入缝隔离，便于单测与负载 harness 使用 fake？
- [ ] 是否新增包级全局变量？优先依赖注入；确需全局则加锁并注明生命周期
- [ ] 入口/渠道层是否为了常量或文档反向依赖了 HTTP 层？共享内容放中立包
- [ ] 若确需新增豁免：在第三节登记，说明原因与收敛计划
