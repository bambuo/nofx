// 策略工作室类型
export interface Strategy {
  id: string;
  name: string;
  description: string;
  is_active: boolean;
  is_default: boolean;
  is_public: boolean;           // 是否发布到策略市场
  config_visible: boolean;      // 配置参数是否公开可见
  config: StrategyConfig;
  created_at: string;
  updated_at: string;
}

// 策略使用统计
export interface StrategyStats {
  clone_count: number;          // 被复制次数
  active_users: number;         // 当前使用人数
  top_performers?: StrategyPerformer[];  // 表现排名
}

// 策略用户表现排名
export interface StrategyPerformer {
  user_id: string;
  user_name: string;            // 脱敏用户名
  total_pnl_pct: number;        // 总收益率百分比
  total_pnl: number;            // 总 PnL 金额
  win_rate: number;             // 胜率
  trade_count: number;          // 成交笔数
  using_since: string;          // 开始使用时间
  rank: number;                 // Rank
}

export interface PromptSectionsConfig {
  role_definition?: string;
  trading_frequency?: string;
  entry_standards?: string;
  decision_process?: string;
}

export interface StrategyConfig {
  // 策略类型："ai_trading"（默认）或 "grid_trading"
  strategy_type?: 'ai_trading' | 'grid_trading';
  // 语言设置："zh" 表示中文，"en" 表示英文
  // 决定数据格式化和提示词生成所用语言
  language?: 'zh' | 'en';
  // AI 交易配置。下方的旧扁平字段仅用于兼容
  // 按策略类型拆分 schema 之前返回的旧数据。
  ai_config?: AIStrategyConfig;
  coin_source?: CoinSourceConfig;
  indicators?: IndicatorConfig;
  custom_prompt?: string;
  risk_control?: RiskControlConfig;
  prompt_sections?: PromptSectionsConfig;
  // 网格交易配置（仅 strategy_type 为 'grid_trading' 时使用）
  grid_config?: GridStrategyConfig | null;
  publish_config?: PublishStrategyConfig;
}

export interface AIStrategyConfig {
  coin_source: CoinSourceConfig;
  indicators: IndicatorConfig;
  custom_prompt?: string;
  risk_control: RiskControlConfig;
  prompt_sections?: PromptSectionsConfig;
}

export interface PublishStrategyConfig {
  is_public: boolean;
  config_visible: boolean;
}

// 网格交易专用配置
export interface GridStrategyConfig {
  // 交易对（例如 "BTCUSDT"）
  symbol: string;
  // 网格层数（5-50）
  grid_count: number;
  // 以 USDT 计的总投入
  total_investment: number;
  // 杠杆倍数（1-20）
  leverage: number;
  // 价格上限（0 = 根据 ATR 自动计算）
  upper_price: number;
  // 价格下限（0 = 根据 ATR 自动计算）
  lower_price: number;
  // 使用 ATR 自动计算上下界
  use_atr_bounds: boolean;
  // 计算边界所用的 ATR 倍数（默认 2.0）
  atr_multiplier: number;
  // 仓位分布："uniform" | "gaussian" | "pyramid"
  distribution: 'uniform' | 'gaussian' | 'pyramid';
  // 触发紧急退出前的最大回撤百分比
  max_drawdown_pct: number;
  // 单个仓位的止损百分比
  stop_loss_pct: number;
  // 每日亏损限额百分比
  daily_loss_limit_pct: number;
  // 仅使用 maker 订单以降低手续费
  use_maker_only: boolean;
  // 根据箱体突破自动调整网格方向
  enable_direction_adjust?: boolean;
  // long_bias/short_bias 模式下的方向偏置比例（默认 0.7 = 70%/30%）
  direction_bias_ratio?: number;
}

export interface CoinSourceConfig {
  source_type: 'static' | 'hyper_all' | 'hyper_main' | 'hyper_rank';
  static_coins?: string[];
  excluded_coins?: string[];   // 排除的币种列表
  use_hyper_all?: boolean;
  use_hyper_main?: boolean;
  hyper_main_limit?: number;
  hyper_rank_category?: 'stock' | 'commodity' | 'index' | 'forex' | 'pre_ipo' | 'crypto' | 'all';
  hyper_rank_direction?: 'gainers' | 'losers' | 'volume';
  hyper_rank_limit?: number;
}

export interface IndicatorConfig {
  klines: KlineConfig;
  // 原始 OHLCV K 线数据 —— AI 分析必需
  enable_raw_klines: boolean;
  // 技术指标（可选）
  enable_ema: boolean;
  enable_macd: boolean;
  enable_rsi: boolean;
  enable_atr: boolean;
  enable_boll: boolean;
  enable_volume: boolean;
  enable_oi: boolean;
  enable_funding_rate: boolean;
  ema_periods?: number[];
  rsi_periods?: number[];
  atr_periods?: number[];
  boll_periods?: number[];
  external_data_sources?: ExternalDataSource[];
}

export interface KlineConfig {
  primary_timeframe: string;
  primary_count: number;
  longer_timeframe?: string;
  longer_count?: number;
  enable_multi_timeframe: boolean;
  // 新增：支持选择多个时间周期
  selected_timeframes?: string[];
}

export interface ExternalDataSource {
  name: string;
  type: 'api' | 'webhook';
  url: string;
  method: string;
  headers?: Record<string, string>;
  data_path?: string;
  refresh_secs?: number;
}

export interface RiskControlConfig {
  // 同时持有的最大币种数（由代码强制）
  max_positions: number;

  // 交易杠杆 —— 开仓时使用的交易所杠杆（AI 指导）
  btc_eth_max_leverage: number;    // BTC/ETH 最大交易所杠杆
  altcoin_max_leverage: number;    // 山寨币最大交易所杠杆

  // 仓位价值比例 —— 单仓名义价值 / 账户净值（由代码强制）
  // 最大仓位价值 = 净值 × 此比例
  btc_eth_max_position_value_ratio?: number;     // 默认：5（BTC/ETH 最大仓位 = 5x 净值）
  altcoin_max_position_value_ratio?: number;     // 默认：1（山寨币最大仓位 = 1x 净值）

  // 风险参数
  max_margin_usage: number;        // 最大保证金利用率，例如 0.9 = 90%
  min_position_size: number;       // 最小仓位规模，以 USDT 计（由代码强制）
  min_risk_reward_ratio: number;   // 最低盈亏比
  min_confidence: number;          // 开仓所需的最低 AI 置信度
  enforce_market_risk_reward?: boolean;
  enforce_max_margin_usage?: boolean;
  enforce_min_confidence?: boolean;
}
