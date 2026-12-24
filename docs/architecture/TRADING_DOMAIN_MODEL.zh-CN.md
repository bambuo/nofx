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

## 仍保留在边界层的内容

- 各交易所实现仍在 `Trader` 的 `map[string]any` 后面，后续新实现可以直接实现 `ExecutionVenue`，旧实现无需一次性重写。
- 保护单、网格限价单和交易所自身订单同步仍使用旧接口；网格状态迁移已完成，但网格下单尚未全部改造成 `OrderIntent`。
- `Fill` 领域模型已建立，现有 OrderSync 批量成交落库仍沿用各交易所同步代码，后续可逐家改为产生 `Fill`。
- 交易提议和风控仍使用 `float64` 以兼容 AI 协议和既有风控数值；账户、仓位、订单与成交规范边界已使用十进制类型。
- 客户端订单号已进入 `OrderIntent`/`OrderReport`，但旧交易所方法本身不接受客户端订单号，因此提交前持久化与跨重启防重复仍属于下一阶段。
- 数据库表、HTTP 响应视图和交易所原始载荷保持原结构，由边界适配器转换。
