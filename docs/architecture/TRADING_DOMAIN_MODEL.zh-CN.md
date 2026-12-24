# 交易领域模型落地记录

## 已落地的第一阶段

第一阶段目标是收口 AI 交易提议和集中风控，不修改数据库表，也不一次性重写全部交易所适配器。

```text
AI 文本
  → kernel.Decision（仅作为模型协议 DTO）
  → domain/trading 构造器校验
  → RiskPolicy 预检/调整
  → []trading.Proposal（完整计划）
  → 排序、候选范围过滤、安全模式、限流
  → 下单前 RiskPolicy 实时复核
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

### 集中风控

`trading.RiskPolicy` 是纯计算对象，不访问网络，也不读取数据库。

- `PreflightOpen`：在 AI 决策进入计划前检查杠杆、账户权益对应的单币名义价值、最小开仓额和风险收益比；超限杠杆返回调整后的提议和调整记录。
- `ReviewOpenForExecution`：下单前使用最新账户权益、可用余额和持仓数再次复核；计算最大可开名义价值和保证金约束，返回最终可执行规模。
- `ClassifyAsset`：统一选择 BTC/ETH、XYZ 或山寨币档位。
- `SortProposals`：先平仓、后开仓、最后持有/等待。

旧的风控常量与重复计算已从 `AutoTrader` 执行器移出。`kernel` 与 `trader` 只负责把策略配置和当前账户快照转换为领域输入。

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

`legacyVenue` 把现有 map 型 `Trader` 接口包装为 `ExecutionVenue`。交易所 SDK 字段、字符串数字和状态别名只在适配器内部处理。AutoTrader 的账户/仓位读取、开仓前风控、开平仓提交和挂起订单查询已走该端口；原 `Trader` 接口继续供保护单、杠杆/保证金设置、网格限价单和交易所同步使用。

## 可执行策略与版本

`domain/strategy` 把策略配置编译成不可变的 `Spec`：

- 只包含会影响执行的交易对象范围、指标周期、风控策略和网格参数。
- 提示词、发布设置继续作为产品/展示配置。
- AI 风控直接产出 `trading.RiskPolicy`，运行中的 AutoTrader 保存编译结果。
- `schema_version` 写入策略 JSON；未带版本的旧数据在解码时迁移到版本 1，高于当前版本的数据会被拒绝。
- 创建和更新策略在保存前执行语义校验，无效的随机币池、周期、风险区间或网格边界不会落库。

## 网格层级状态机

`domain/grid` 定义了 `empty → submitting → pending_confirmation → pending → filled → stopped → empty` 的受控迁移。

- `GridLevelInfo.State` 与 `Side` 已改为强类型。
- 提交、拒绝、确认未知、挂单、部分成交、终态成交、撤销和重置均通过状态机事件。
- `OrderReport` 通过统一归约函数映射到层级状态，未知状态保持原有保留状态，撤销但已有部分成交的记录会进入 `filled`。
- 网格价格、仓位和预算计算保持原行为，原有恢复/并发/部分成交测试继续通过。

## 第二阶段：强类型交易所边界与受管生命周期

公开的 `types.Trader` 接口现在直接嵌入 `domain/trading.ExecutionVenue`，不再返回 `map[string]any`。
各交易所的旧实现只满足包内 `LegacyTrader` 接口，由 `trader.ExchangeClient` 中的
`legacyVenue` 适配为规范类型。`AutoTrader`、网格执行、手动平仓、余额探针和仓位快照
均只持有类型化端口，应用层不再读取交易所原始字段。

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
- 旧交易所 SDK 适配实现保留 `LegacyTrader` 的同步 map 方法作为协议转换层；它不暴露给交易核心，
  新交易所应直接实现 `ExecutionVenue`。同步旧调用在类型化端口处观察取消，底层 HTTP 客户端仍保留
  原有超时上限。
- `Fill` 仍由各交易所 OrderSync 解析后落库，订单同步查询已经接收 context，但尚未统一改造成
  单一批量 `Fill` 写入服务。
- AI 协议 DTO 和提示词/风控计算仍使用 `float64` 以保持协议兼容；凡进入执行或持久化边界的
  金额、数量、价格和幂等键都先转换为领域值。
