# 交易领域模型落地记录

## 已落地的第一阶段

第一阶段目标是收口 AI 交易提议和集中风控，不修改数据库表，也不一次性重写全部交易所适配器。

```text
AI 文本
  → kernel.Decision（仅作为模型协议 DTO）
  → domain/trading 构造器校验
  → risk.Policy 预检/调整
  → []trading.Proposal（完整计划）
  → 排序、候选范围过滤、安全模式、限流
  → 下单前 risk.Policy 实时复核
  → 交易执行
```

### 领域类型

`domain/trading` 不依赖 Gin、GORM、模型提供商或交易所 SDK：

- `OpenPosition`：方向、杠杆、名义价值、止损、止盈。
- `ClosePosition`：只描述要平哪个方向，实际数量在运行时读取权威仓位。
- `Hold`：持有或用例层的等待，不产生订单。
- `Proposal`：封闭接口，执行层按具体类型分派，不再对动作字符串执行 `switch`。
- `Action`：只作为日志、审计、提示词和持久化的稳定序列化名称。
- `PositionSide`：与订单方向 `BUY/SELL` 分开，避免混用。

构造器在对象进入执行计划前拒绝缺字段和非法组合，例如开仓缺少杠杆、方向与止损止盈关系矛盾、置信度越界。开仓不再携带订单 ID，平仓不再携带杠杆和保护价字段。

### 风控规则组件

[`domain/risk`](../../domain/risk) 依赖 `domain/trading` 的强类型提议。策略编译、AI 预检和未加载编译结果时的执行回退统一使用 `RiskControlConfig.RiskInput().Policy()` 构建参数。风控包只接收快照，不读取数据库、行情服务或系统时钟。

| 场景 | 入口 | 顺序和约束 |
| --- | --- | --- |
| AI 开仓预检 | `Policy.PreflightOpen` | 检查提议，限制杠杆，验证权益，检查单仓价值、最低开仓额、历史盈亏比，观察置信度。单仓价值超过上限的 101% 时拒绝。 |
| 周期节流 | `CheckOpenActivity`、`CheckHolding` | 每周期最多 6 笔，每小时最多 30 笔，同标的平仓后冷却 30 分钟。普通平仓有 45 分钟最短持有和 90 分钟小幅波动窗口，保留原止损、止盈例外。 |
| 实时开仓 | `SameSidePosition`、`MarketPrice`、`Policy.ReviewOpenForExecution` | 用实时仓位检查同向重复开仓和数量上限。按最新权益、调整后的杠杆和可用余额依次缩量，最后复核最低金额。无效价格或非有限余额阻止开仓。 |
| 持仓保护 | `TrailingDrawdown.Evaluate` | 当前收益超过 5% 且从盈利峰值回撤至少 40% 时建议平仓。紧急退出直接使用受管订单流程，绕过普通交易节流。 |
| 网格 | `SizeGridEntry`、`GridBudget.Check` | 先限制每档数量，再检查持仓敞口、待成交金额与新增订单的总和。交易员在同一把锁内校验成交版本、检查预算并预留数量。 |
| 网格保护 | `EquityDrawdown`、`DailyLoss`、`StopLoss` | 分别建议退出网格、暂停新增仓位、关闭触发止损的仓位。交易员负责撤单、幂等提交和成交确认。 |

#### 规则组合与审计

`Pipeline[T]` 按声明顺序运行 `Rule[T]`。新增规则时选择对应阶段的快照类型，提供稳定的规则 ID，在该阶段显式排列顺序，并测试临界值、缺失数据以及与前后规则的交互。只有 `adjust` 可以更新下一条规则的输入。快照中所有引用保持只读。空规则链、未初始化结果、`reject` 和 `unavailable` 均终止执行，不返回可用提议。`warn` 仅记录偏差。

AI 提议的预检结果保存在决策记录的 `decision_json` 内，每条决策包含本地生成的 `preflight`。执行阶段的 `decisions[].risk_checks` 记录节流和开仓检查，调整项包含 `before` 与 `after`。两者均使用已有 JSON 字段，历史记录可以没有这些信息。助手的 `inspect_trader` 在核验归属后仅返回最近五个周期中最多 12 条非通过结果，不返回原始决策、提示词或推理内容。

#### 兼容性和限制

- AI 策略的 `risk_control` 支持三个独立开关。`enforce_market_risk_reward`、`enforce_max_margin_usage` 和 `enforce_min_confidence` 缺省或为 `false` 时只记录观察结果。设为 `true` 后，不符合对应阈值的开仓会被拒绝。
- 真实盈亏比强制模式跳过历史 20% 隐含入场点检查，在下单前使用交易所报价核对止盈、止损和 `min_risk_reward_ratio`。观察模式保留原有预检和行情快照。参考价与最终成交价可能不同。
- 保证金规则用已用保证金加上最终名义价值除以杠杆，再除以账户权益，与 `max_margin_usage` 比较。强制模式需要可信的保证金及权益数据。强制模式逐笔读取账户，字段缺失、权益非正、币种不一致或账户模式无法核实时拒绝开仓。可用余额仍按原有规则缩量。
- 最低置信度在预检阶段记录偏差，强制模式在开仓执行阶段按 `min_confidence` 拦截，平仓继续使用原有流程。运行中的交易员在重新加载策略后使用新配置。
- 节流沿用最近 100 条订单的查询范围。历史查询失败会记录警告，继续执行其余检查。账户、持仓和行情读取失败仍阻止开仓。

#### 最大保证金利用率的适配器口径

| 交易所 | 可强制执行的账户及数据来源 |
| --- | --- |
| Binance | USDⓈ-M 单资产账户的 USDT 资产权益、持仓初始保证金和挂单初始保证金。账户汇总字段用于旧数据展示，缺少 USDT 明细时不能用于强制执行。[账户接口](https://developers.binance.com/docs/derivatives/usds-margined-futures/account/rest-api/Account-Information-V2) |
| Aster | 使用非 Join Margin 合约账户接口的 USDT 资产明细，包含权益、持仓与挂单初始保证金。旧余额接口的仓位估算仍用于观察。[合约账户接口](https://asterdex.github.io/aster-api-website/futures-v3/account%26trades/) |
| Bitget | Classic USDT-FUTURES 单资产账户的权益、全仓占用与逐仓占用。采用账户接口报告的占用范围。[合约账户列表](https://www.bitget.com/docs/catalog/classic-contract-account/classic-contract-account) |
| Bybit | UTA 普通全仓模式的 USD 总权益与总初始保证金。逐仓、组合保证金和未知模式拒绝强制校验。[账户模式](https://bybit-exchange.github.io/docs/v5/account/account-info) · [钱包余额](https://bybit-exchange.github.io/docs/v5/account/wallet-balance) |
| Gate | USDT 经典合约账户。权益使用余额加未实现盈亏，占用使用仓位和挂单保证金。新版经典模式分别读取全仓和逐仓的仓位占用。统一账户、组合保证金及缺字段的响应无法用于强制执行。[合约账户接口](https://www.gate.com/docs/developers/apiv4/en/futures/#list-futures-accounts) |
| KuCoin | USDT Futures 账户权益，加总持仓与挂单保证金作为已用保证金。币种和字段必须明确。[合约账户接口](https://www.kucoin.com/docs-new/docs-new/rest/account-info/account-funding/get-account-futures) |
| OKX | 多币种保证金账户的 USD 总权益和全仓初始保证金。账户存在逐仓权益、币种级挂单冻结无法归属或缺少相关字段时拒绝开仓。[账户余额接口](https://tr.okx.com/docs-v5/en/#trading-account-rest-api-get-balance) |
| Hyperliquid | 标准账户（`disabled`）按目标 DEX 查询清算账户，使用 `marginSummary.accountValue`、`marginSummary.totalMarginUsed` 和 `withdrawable`。统一账户（`unifiedAccount`）仅支持主 DEX 的 USDC 全仓开仓，且须确认所有使用同一 USDC 池的 DEX 均无仓位和新增风险挂单，USDC 无冻结或借贷。该场景以 USDC 余额为权益，已用保证金为零，并按标的买卖两侧较低的可用保证金限制开仓。其他情形拒绝强制开仓。[账户抽象模式](https://hyperliquid.gitbook.io/hyperliquid-docs/trading/account-abstraction-modes) · [合约数据接口](https://hyperliquid.gitbook.io/hyperliquid-docs/for-developers/api/info-endpoint/perpetuals) |
| Lighter | 经典账户的全仓开仓，使用同一账户的 `cross_asset_value` 和 `cross_initial_margin_requirement`。已有全仓挂单必须逐笔确认只减仓，且数量与账户统计一致。逐仓 `allocated_margin` 只表示划拨资金，目前未核实可用于提交前复核的逐仓权益及初始保证金数据来源。[账户接口 OpenAPI](https://raw.githubusercontent.com/elliottech/lighter-python/main/openapi.json) |
| Indodax | 现货账户的 IDR 余额和冻结余额只能描述现金及挂单资金。现货账户无合约保证金口径，保持观察，开启强制模式时无法校验开仓。[现货能力说明](https://help.indodax.com/hc/en-us/articles/34182765597209-Does-Indodax-have-a-maintenance-fee-margin-call-leverage-etc) |

策略缺省或显式关闭 `enforce_max_margin_usage` 时按观察模式运行。交易所返回的权益和已用保证金按同一币种比较。新增占用继续按项目现有的稳定币美元名义金额口径估算，实际占用以交易所结果为准。

Hyperliquid 的统一账户检查在读取挂单和仓位前后复核 USDC 余额。交易所尚未明确现货余额对合约未实现盈亏的处理，也未提供这些查询的共同快照标识。有仓位时不使用现货余额推算权益，单个 DEX 的权益也不纳入共享资金池的合计。[统一账户权益及快照讨论](https://github.com/hyperliquid-dex/hyperliquid-python-sdk/issues/346)

Lighter 的公开 OpenAPI 把逐仓风险参数用于清算前后记录，未提供返回这些参数的下单前账户快照。Lighter 的 `ApplyContractSettings` 在同一次交易所更新中提交杠杆和目标保证金模式，并记录已确认的模式；后续 `SetLeverage` 保留该模式。最大保证金利用率的强制复核仍只接受经典账户全仓数据。

### 执行层变化

- `kernel.FullDecision` 保留原始 `Decisions` 用于审计，同时携带通过校验的 `Proposals`。
- `AutoTrader.runCycle` 对 `Proposals` 排序、过滤和限流；安全模式只根据 `Action.IsOpen()` 决策。
- `store.DecisionAction` 是持久化 DTO，由领域提议显式映射生成。
- 开仓挂起与补保护单状态不再保存整份 `kernel.Decision`，只保存执行所需的不可变订单计划和动作记录。
- 候选币过滤在发现别名解析后，会把提议中的交易对象规范化为策略集合中的正式符号，避免后续用旧别名下单。
- 旧 `finishOpen` / `submitOpen` 字符串接口只保留为已有底层测试的兼容包装；生产路径使用 `OpenPosition`。

## 账户、仓位与订单生命周期

`domain/trading/execution.go` 新增了规范执行模型：

- `InstrumentID`：交易场所与交易所本地符号共同构成对象身份。
- `AccountSnapshot`：权益、钱包余额、可用余额、未实现盈亏和保证金。
- `PositionSnapshot`：方向、非负数量、成本价、标记价、杠杆、浮盈亏和保护信息。
- `OrderIntent`：把开仓/平仓意图、订单方向、仓位方向、数量单位、客户端订单号和只减仓语义分开。
- `OrderReport`：提交或查询返回的累计订单快照，状态包含 `UNKNOWN`、待确认、挂单、部分成交、已成交、撤销、拒绝和过期。
- `Fill`：增量成交模型，以交易所成交 ID 作为幂等键。
- `Money`、`Price`、`Quantity`：基于十进制金额/价格/数量的值类型，禁止把不同币种直接相加。

交易所 SDK 字段、字符串数字和状态别名只存在于适配器内部。领域模型、交易引擎和受管订单流程统一使用规范类型。各适配器按实际实现的窄接口声明交易能力，见下文“交易能力接口”。

## 交易能力接口

[`domain/trading/capabilities.go`](../../domain/trading/capabilities.go) 将原来的交易所全量接口拆为按任务组合的窄接口。接口存在只表示适配器承诺该能力；若能力受账户模式、产品、标的或当前数据可用性限制，具体方法仍返回结构化错误。

| 接口 | 职责 | 主要使用方 |
| --- | --- | --- |
| `AccountReader` | 获取账户展示、余额同步和一般风控使用的快照 | 仪表盘、余额同步、交易上下文 |
| `DerivativePositionReader` | 只查询合约仓位 | 自动交易、网格、风控 |
| `SpotBalanceReader` | 分别返回现货资产的可用数量和冻结数量 | 现货页面和手动卖出 |
| `MarketQuoteReader` | 读取场所报价 | 强制盈亏比核验和手动订单定价 |
| `DerivativeOrderExecutor` | 提交合约开平仓意图并返回规范回执 | 自动交易、网格、手动平仓 |
| `SpotOrderExecutor` | 提交独立现货限价或市价订单意图 | Indodax 现货买卖 |
| `OrderCapabilityReporter` | 声明当前执行器支持的订单类型与仓位效果 | 自动交易和网格启动校验 |
| `OrderResolver` | 按交易所实际返回的 `OrderReference` 查询回执 | 幂等恢复、补保护单、网格恢复 |
| `OpenOrderReader`、`OrderCanceler` | 查询当前普通挂单并撤销普通订单 | 网格、订单维护、状态查询 |
| `ProtectionManager` | 提交和撤销交易所侧保护性条件单 | 开仓后的止盈止损 |
| `ContractSettingsWriter` | 将杠杆和保证金模式作为同一目标提交并确认生效 | 自动开仓、网格初始化 |
| `LeverageConfigurator` | 只修改杠杆；供官方接口允许独立配置杠杆的适配器使用 | 当前 KuCoin 同时实现 |
| `OpenMarginReviewer` | 返回强制保证金规则需要的新鲜权益、已用保证金和可用余额 | 最大保证金利用率强制执行 |
| `OrderBookReader`、`TradeHistoryReader`、`SpotTradeHistoryReader` | 查询盘口、合约已实现盈亏历史或现货成交历史 | 可选分析、报表 |

`DerivativeVenue` 组合自动合约交易必需的核心角色：账户、合约仓位、报价、合约订单、订单查询、当前挂单和普通撤单。`SpotVenue` 使用现货余额和现货订单角色。订单格式化和历史查询不再属于核心执行角色。适配器可保留内部或兼容方法，但调用方只依赖自己的接口。

### 当前适配器声明

| 适配器 | 核心角色 | 已显式实现的附加能力与差异 |
| --- | --- | --- |
| Aster、Binance、Bitget、Bybit、OKX | `DerivativeVenue` | 支持市价和限价的开平仓。`ProtectionManager`、`ContractSettingsWriter`、`OpenMarginReviewer`、`OrderBookReader`、`TradeHistoryReader`。客户端数字索引查询不受支持，统一通过订单号解析。 |
| Gate | `DerivativeVenue` | 官方合约 API 支持市价和限价订单。通过合约设置接口将全仓映射为 `leverage=0` 与 `cross_leverage_limit`，将逐仓映射为非零 `leverage`。实现 `ProtectionManager`、`ContractSettingsWriter`、`OpenMarginReviewer`、`OrderBookReader`、`TradeHistoryReader`。`ResolveOrder` 按官方订单接口支持交易所订单号或带 `t-` 前缀的客户端订单文本。 |
| KuCoin | `DerivativeVenue` | 官方下单接口支持市价和限价订单、GTC/IOC/FOK、只挂单以及逐仓或全仓。使用官方切换保证金模式接口和杠杆接口实现 `ContractSettingsWriter`，并在后续开仓请求中携带已配置模式。实现 `ProtectionManager`、`LeverageConfigurator`、`OpenMarginReviewer`、`OrderBookReader`、`TradeHistoryReader`。 |
| Hyperliquid | `DerivativeVenue` | `ProtectionManager`、`ContractSettingsWriter`、`OpenMarginReviewer`、`OrderBookReader`、`TradeHistoryReader`。杠杆和模式在一次交易所更新中生效。 |
| Lighter | `DerivativeVenue` | `ProtectionManager`、`ContractSettingsWriter`、`OpenMarginReviewer`、`OrderBookReader`、`TradeHistoryReader`。`ResolveOrder` 支持数字客户端索引并优先使用；合约设置原子更新并保存已确认的模式。 |
| Indodax | `SpotVenue` | 现货余额查询、限价买卖和市价买卖。市价买入使用 IDR 金额，市价卖出使用基础币数量。实现官方公共深度接口作为 `OrderBookReader`，并使用 `getOrderByClientOrderId` 通过客户端订单号解析回执。配置独立的 Trade API 2.0 密钥后实现 `SpotTradeHistoryReader`，通过 `GET /api/v2/myTrades` 查询成交；缺少专用密钥时返回 `ErrUnsupportedCapability`。保留现货角色，不实现合约能力。 |

官方接口依据：

- Gate：[创建合约订单](https://www.gate.com/docs/developers/apiv4/en/futures/)说明限价单价格与 TIF，[更新仓位杠杆](https://www.gate.com/docs/developers/apiv4/en/futures/#update-position-leverage)说明全仓与逐仓映射，SDK 的 `ListFuturesOrderBook` 对应官方合约盘口。
- KuCoin：[添加订单](https://www.kucoin.com/docs-new/rest/futures-trading/orders/add-order.md)、[切换保证金模式](https://www.kucoin.com/docs-new/rest/futures-trading/positions/switch-margin-mode.md)、[部分深度](https://www.kucoin.com/docs-new/rest/futures-trading/market-data/get-part-orderbook.md)。
- Indodax：[公共深度接口](https://github.com/btcid/indodax-official-api-docs/blob/master/Public-RestAPI.md)、[TAPI v1 下单及按客户端订单号查询](https://github.com/btcid/indodax-official-api-docs/blob/master/Private-RestAPI.md)、[Trade API 2.0 私有接口及 myTrades](https://github.com/btcid/indodax-official-api-docs/blob/master/INDODAX-TradeAPI-2-Private.md)。

`AutoTrader` 只接受 `DerivativeVenue`。把 Indodax 配置成自动合约交易员会在创建阶段返回 `ErrUnsupportedCapability`。交易所账户探测和余额同步只依赖 `AccountReader`；手动平仓通过 `ExchangeClient` 选择合约或现货角色，现货只卖出可用持仓并提交带明确价格的限价卖单。

### 订单引用、设置与错误

- `OrderReference` 保存订单号、客户端订单号或交易所返回的正整数客户端索引。适配器通过 `ResolveOrder` 决定自己支持哪种引用。Lighter 优先使用数字索引。Indodax 可调用官方 `getOrderByClientOrderId`。Gate 可使用官方订单接口的 `text` 客户端订单标识。其余合约适配器使用交易所订单号。没有可用引用的订单保持未决，不自动重发。
- `ContractSettingsWriter.ApplyContractSettings` 的后置条件是所有请求设置已生效。Hyperliquid 和 Lighter 在同一次请求中同时写入杠杆和模式。Gate 使用官方仓位杠杆接口表达两种模式。KuCoin 调用官方保证金模式切换接口后更新杠杆，并记录已确认模式供后续开仓使用。其他合约适配器组合调用官方设置方法。部分成功的调用返回包含各项失败原因的错误。
- `OpenMarginReviewer.ReviewOpenMargin` 取代开仓路径中的匿名接口断言。它只返回同一口径的权益与已用保证金。展示快照中的缓存、估算和回退值不作为强制执行依据。执行阶段遇到复核器缺失或返回不可用数据会写入风控审计并阻止开仓。
- `ErrUnsupportedCapability` 表示场所或账户模式不支持请求能力；`ErrCapabilityUnavailable` 表示能力存在但当前数据或确认不可用。`CapabilityError` 保留操作原因和原始错误，调用方可使用 `errors.Is` 区分能力限制与传输故障。
- Indodax 的 TAPI v1 交易密钥与 Trade API 2.0 密钥由官方定义为两套独立凭证。交易所配置将 TAPI v2 API Key 与 Secret 单独加密保存；轮换成交历史凭证不会替换现货余额、下单和撤单使用的 TAPI v1 凭证。历史读取使用 HMAC-SHA256、毫秒时间戳、7 天内时间范围和服务允许的 10–1000 条限制。现货成交模型包含买卖方向、成交数量、计价金额、佣金资产和 maker 标志，不用合约已实现盈亏模型表示。
- `OrderCapabilityReporter` 返回当前适配器支持的订单类型与效果。`submitOrder` 在持久化和提交前校验组合，拒绝不支持的订单不会进入适配器。网格初始化还要求限价开仓和市价平仓。能力必须按现有交易所官方 API 和适配器实现共同核实；官方支持而项目缺失的能力应补实现后再声明。
- 自动交易员创建时解析并保存可选能力。保护单不可用时记录明确警告，保留本地风险监控路径；强制保证金复核不可用时，开启该策略的交易会被阻止，不会将展示快照当作可靠数据。

## 可执行策略与版本

`domain/strategy` 把策略配置编译成不可变的 `Spec`：

- 只包含会影响执行的交易对象范围、指标周期、风控策略和网格参数。
- 提示词、发布设置继续作为产品/展示配置。
- AI 风控直接产出 `risk.Policy`，运行中的 AutoTrader 保存编译结果。
- `schema_version` 写入策略 JSON；未带版本的旧数据在解码时迁移到版本 1，高于当前版本的数据会被拒绝。
- 创建和更新策略在保存前执行语义校验，无效的随机币池、周期、风险区间或网格边界不会落库。

## 网格层级状态机

`domain/grid` 定义了 `empty → submitting → pending_confirmation → pending → filled → stopped → empty` 的受控迁移。

- `GridLevelInfo.State` 与 `Side` 已改为强类型。
- 提交、拒绝、确认未知、挂单、部分成交、终态成交、撤销和重置均通过状态机事件。
- `OrderReport` 通过统一归约函数映射到层级状态，未知状态保持原有保留状态，撤销但已有部分成交的记录会进入 `filled`。
- 网格价格、仓位和预算计算保持原行为，原有恢复/并发/部分成交测试继续通过。

## 第二阶段：强类型交易所边界与受管生命周期

公开类型化边界不再返回 `map[string]any`。自动合约交易员依赖 `DerivativeVenue` 核心角色，
保护单、合约设置和强制保证金数据通过独立能力接口声明。应用层不再读取交易所原始字段。

### 金额、精度与订单状态

- `AccountSnapshot` 的权益、钱包余额、可用余额、未实现盈亏和保证金全部改为带币种的 `Money`；
  仓位、订单与成交继续使用 `Price`、`Quantity`、`Money` 十进制值类型。
- `Precision` 提供步长或小数位构造、十进制向下/最近/向上对齐与固定精度格式化，
  并提供 `InstrumentRules.Normalize` 统一检查最小/最大数量和最小名义价值。
  十家交易所的 `FormatQuantity` 均已改用该领域规则，去掉各自的 `math.Floor`/浮点乘法。
- `OrderStateMachine` 定义完整迁移表。`ApplyOrderReport` 拒绝终态回退、对象身份变化、
  累计成交量减少和未知态覆盖已知状态；仓储层 `UpdateOrderStatus`/`UpdateOrderReceipt`
  在写数据库前执行同一规则。

### 幂等键与持久化留痕

- `IdempotencyKey` 是受校验的值类型（最长 32 个交易所安全字符），
  `DeriveIdempotencyKey` 用带长度前缀的 SHA-256 从交易员、周期、标的和动作生成稳定键。
- 自动开仓、平仓、网格与保护单均使用确定性键。`submitOrder` 在调用交易所前把订单意图
  以 `PENDING_SUBMISSION` 写入订单表，再回写 `OrderReport` 的规范状态、成交量、均价和手续费。
- 订单表为 `(trader_id, client_order_id)` 建立非空唯一索引。相同键的终态请求直接重放已持久化回执；
  结果未知但已获得客户端索引的订单先按索引查询恢复；没有交易所引用的未知订单返回
  `ErrIdempotentOrderPending`，不会自动重复提交。

### Context 取消与等待

- `AutoTrader.RunContext`、`Start`、`StartWithExit` 和 `Stop` 管理同一运行句柄。
  `Start` 在返回前登记取消函数和完成通道，消除 `go Run()` 与 `Stop()` 的竞态；`Stop` 取消后
  等待主周期、回撤监控和订单同步全部退出。
- 交易、网格、风控、保护单、账户查询和行情预取都沿调用链传递 `context`；轮询和短延迟改用
  可取消等待。`market.GetWithExchangeContext` 与 `GetWithTimeframesContext` 把取消传播至 K 线、
  OI、资金费率和 Hyperliquid/CoinAnk 请求。
- `mcp.ContextAIClient.CallWithMessagesContext` 绑定 HTTP 请求 context，并让重试等待随取消立即返回；
  `kernel.GetFullDecisionWithStrategyContext` 与 `GetGridDecisionsContext` 把它用于交易 AI 调用。
  Google ADK 对话助手继续直接使用请求 context。
- `syncloop.RunContext` 不再自行创建无法等待的 goroutine，而是由调用方在 `WaitGroup` 中跟踪；
  九家支持订单同步的交易所都实现阻塞式 `RunOrderSync`，同步查询使用带 context 的 HTTP/SDK 方法。

## 边界内保留的实现细节

- 数据库表、HTTP 响应视图保持原结构，由领域对象与 DTO 显式转换；持久化数值仍按既有列类型存储。
- 新交易所按产品实现 `DerivativeVenue` 或 `SpotVenue`，并按真实能力声明可选接口。同步旧调用在类型化端口处观察取消，底层 HTTP 客户端仍保留原有超时上限。
- `Fill` 仍由各交易所 OrderSync 解析后落库，订单同步查询已经接收 context，但尚未统一改造成
  单一批量 `Fill` 写入服务。
- AI 协议 DTO 和提示词/风控计算仍使用 `float64` 以保持协议兼容；凡进入执行或持久化边界的
  金额、数量、价格和幂等键都先转换为领域值。
