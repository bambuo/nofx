# 交易员决策周期负载基线

> 对应优化项：第六项「测试与负载」第二批 —— 负载测试 harness。
> 采集时间：2026-12-27；采集机器：Apple M4 Pro / 12 核 / 24 GB / go1.27.5 darwin/arm64。

## 运行方式

harness 使用 `load` build tag，默认不进入 `go test ./...`：

```bash
# 默认完整矩阵（N=10/50/100 × AI 延迟 0/200ms × store 关闭/共享 SQLite）
go test -tags=load -run TestLoadTraderCycle -v -timeout 10m ./trader/

# 快速冒烟
LOAD_TRADERS=2 LOAD_CYCLES=1 LOAD_AI_LATENCY_MS=0 LOAD_WITH_STORE=0,1 \
  go test -tags=load -run TestLoadTraderCycle -v ./trader/
```

环境变量：

| 变量 | 默认 | 说明 |
|---|---|---|
| `LOAD_TRADERS` | `10,50,100` | 并发交易员档位（每档跑一遍） |
| `LOAD_CYCLES` | `2` | 每个交易员的周期数（顺序执行） |
| `LOAD_AI_LATENCY_MS` | `0,200` | 模拟 LLM 往返延迟（毫秒，可多档） |
| `LOAD_WITH_STORE` | `0,1` | `0`=store nil（纯计算）；`1`=全部交易员共享一个临时 SQLite |
| `LOAD_VENUE_LATENCY_MS` | `0` | 模拟交易所接口延迟（毫秒） |

## harness 覆盖的真实链路

每个虚拟交易员是一个同包 `AutoTrader`（白盒构造，不走 `NewAutoTrader` 的真实交易所/模型工厂），注入：

- **fake venue**：并发安全的 `loadVenue`，实现 `DerivativeVenue` + `ProtectionManager`（账户 10000 USDT、空持仓、市场价 100）。
- **fake LLM**：`loadAIClient`，实现 `mcp.AIClient` + `ContextAIClient`，可配置延迟；返回一个合法决策 JSON。
- **合成行情**：经 `StrategyEngine.SetMarketDataFetcher`（本轮新增的注入口）返回预生成的 `market.Data`（80 根 15m K 线 + 60 根 4h K 线 + TimeframeData 指标，OI 足够大以通过 15M 流动性过滤），零网络开销。
- **策略配置**：`store.GetDefaultStrategyConfig("en")`，`CoinSource` 改 `static: ["BTCUSDT"]`，每交易员独立 `StrategyConfig`/`StrategyEngine` 实例（避免 `ClampLimits()` 并发改写共享配置）。
- **store 两档**：`store=nil`（决策不落库，纯计算）；或共享临时 SQLite（决策记录/净值快照落库 + 近期成交/统计/未完结订单查询，全部走单连接串行）。
- **决策响应**：`[{"symbol":"DOGEUSDT","action":"hold","confidence":80,...}]` —— DOGEUSDT 不在策略候选范围内，因此仍完整走完「构建上下文 → 提示词生成 → LLM 调用 → JSON 解析 → 提案/风控预检 → 策略宇宙过滤」，但被过滤后不进入执行循环，避免执行成功分支里每条决策固定 1s 的节流等待主导测量。
- 测量期间静音全局日志（`logger.Log`），防止 100 交易员的日志 IO 主导耗时。
- 每场景有正确性断言：零错误、AI 调用次数 == N×cycles、账户快照调用次数 ≥ N×cycles；store 档额外断言 `decision_records` 落库行数 == N×cycles。

## 基线结果

| N | cycles | AI 延迟 | store | 吞吐(周期/s) | 均值 | P50 | P95 | P99 | 最大 | goroutine 增量 | 堆增量(MB) |
|---:|---:|---:|---|---:|---:|---:|---:|---:|---:|---:|---:|
| 10 | 2 | 0s | false | 4913.8 | 2ms | 1ms | 3ms | 3ms | 3ms | 0 | 0.06 |
| 50 | 2 | 0s | false | 10636.8 | 4ms | 3ms | 8ms | 9ms | 9ms | 0 | 0.15 |
| 100 | 2 | 0s | false | 13490.9 | 6ms | 5ms | 13ms | 14ms | 14ms | 0 | 0.00 |
| 10 | 2 | 200ms | false | 49.3 | 202ms | 202ms | 204ms | 205ms | 205ms | 0 | 0.10 |
| 50 | 2 | 200ms | false | 243.6 | 204ms | 203ms | 208ms | 208ms | 209ms | 0 | 0.00 |
| 100 | 2 | 200ms | false | 479.7 | 206ms | 205ms | 215ms | 216ms | 216ms | 0 | 0.00 |
| 10 | 2 | 0s | true | 998.4 | 8ms | 7ms | 16ms | 17ms | 17ms | 0 | 0.02 |
| 50 | 2 | 0s | true | 1311.1 | 31ms | 30ms | 61ms | 63ms | 65ms | 0 | 0.00 |
| 100 | 2 | 0s | true | 1277.7 | 62ms | 57ms | 116ms | 143ms | 147ms | 0 | 0.00 |
| 10 | 2 | 200ms | true | 48.0 | 208ms | 208ms | 209ms | 209ms | 209ms | 0 | 0.10 |
| 50 | 2 | 200ms | true | 216.9 | 225ms | 223ms | 247ms | 251ms | 254ms | 0 | 0.02 |
| 100 | 2 | 200ms | true | 395.5 | 242ms | 239ms | 276ms | 294ms | 295ms | 0 | 0.00 |

> `goroutine 增量` 为场景前后 `runtime.NumGoroutine` 差值（`runCycleContext` 是同步调用，不产生常驻 goroutine；生产 `StartWithExit` 每交易员另有回撤监控 + 订单同步 goroutine）。
> `堆增量` 为场景前后 GC 后 `HeapAlloc` 差值（交易员对象在场景结束后仍被引用，故多为 0～0.15MB）。

## 结论

1. **CPU 不是瓶颈**：纯计算档（store=nil、AI=0ms）下 N=100 的 P95 仅 ~13ms、吞吐 ~13.5k 周期/s —— 提示词构建 + 响应解析 + 风控预检本身开销很小。
2. **共享 SQLite 写入是「100+ 并发交易员」的首要瓶颈**：AI=0ms 档，store 开启后均值从 2ms→8ms（N=10）、4ms→31ms（N=50）、6ms→62ms（N=100），P95 达 116ms、P99 143ms，随 N 近线性恶化。原因：SQLite `SetMaxOpenConns(1)` 单连接串行 + `synchronous=FULL` 逐笔 fsync，且每个周期要写决策大文本 + 净值快照，另有近期成交/统计/未完结订单查询。
   → **100+ 交易员应使用 PostgreSQL**（25 连接池）；SQLite 宜定位单机小规模部署。
3. **LLM 延迟主导真实场景且可并行**：AI=200ms 档，N=100 时均值仅比单次延迟多 ~6ms（无 store）——并发交易员的 LLM 等待互不阻塞；但系统当前**没有全局 AI 并发上限**，100 交易员即 100 个并发模型请求，需要 provider 配额配合（后续可加全局 semaphore）。
4. **隐性固定成本**：生产路径里每条**成功执行**的决策（含 hold）后有固定 1s 的节流等待（`executeProposalWithRecordContext` 成功后 `sleepWithTraderContext(ctx, time.Second)`）；真实周期时延约为「决策链路 + 决策数 × 1s」。harness 用策略宇宙外的 symbol 规避了该项以隔离测量。
5. 本轮新增的 `metrics` 注册表（上一优化项）在 store 档会自动记录每交易员 `CycleCount`/`LastCycleDurationMs`，可作为线上同口径观测口。

## 已知限制

- 合成行情不包含真实网络与 JSON 解析成本；如需压测行情抓取路径本身，另建 mock HTTP 方案。
- 未覆盖 `NewAutoTrader` 真实工厂与 `manager` 多交易员加载/`StartWithExit` 主循环调度（属白盒调用 `runCycleContext` 的同步周期路径）。
- SQLite fsync 受磁盘/文件系统影响，绝对数值在不同机器上会有差异；档位间的相对趋势稳定。
- 后续可评估：Postgres 回归基线、AI 全局并发上限、SQLite WAL + 连接池实验。
