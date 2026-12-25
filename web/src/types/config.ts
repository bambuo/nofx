export interface AIModel {
  id: string
  name: string
  provider: string
  enabled: boolean
  has_api_key?: boolean
  apiKey?: string
  customApiUrl?: string
  customModelName?: string
}

export interface TelegramConfig {
  token_masked: string // 脱敏令牌，例如 "123456:ABC***XYZ"
  is_bound: boolean // 用户是否发送过 /start
  bound_chat_id?: number // 已绑定的 chat ID（如有）
  model_id?: string // 为 Telegram 回复选择的 AI 模型
}

export interface Exchange {
  id: string // UUID（受支持交易所模板为空）
  exchange_type: string // 支持的交易所："binance"、"bybit"、"okx"、"hyperliquid"、"aster"、"lighter"
  account_name: string // 用户定义的账户名称
  name: string // 显示名称
  type: 'cex' | 'dex'
  enabled: boolean
  has_api_key?: boolean
  has_secret_key?: boolean
  has_passphrase?: boolean
  has_indodax_tapi2_api_key?: boolean
  has_indodax_tapi2_secret_key?: boolean
  apiKey?: string
  secretKey?: string
  passphrase?: string // OKX 专用
  testnet?: boolean
  // Hyperliquid 专用
  hyperliquidWalletAddr?: string
  hyperliquidUnifiedAccount?: boolean
  has_hyperliquid_secret?: boolean
  // Aster 专用
  asterUser?: string
  asterSigner?: string
  has_aster_private_key?: boolean
  asterPrivateKey?: string
  // LIGHTER 专用
  lighterWalletAddr?: string
  has_lighter_private_key?: boolean
  has_lighter_api_key_private_key?: boolean
  lighterPrivateKey?: string
  lighterApiKeyPrivateKey?: string
  lighterApiKeyIndex?: number
}

export type ExchangeAccountStatus =
  | 'ok'
  | 'disabled'
  | 'missing_credentials'
  | 'invalid_credentials'
  | 'permission_denied'
  | 'unavailable'

export interface ExchangeAccountState {
  exchange_id: string
  status: ExchangeAccountStatus
  display_balance?: string
  asset?: string
  total_equity?: number
  available_balance?: number
  checked_at: string
  error_code?: string
  error_message?: string
}

export interface ExchangeAccountStateResponse {
  states: Record<string, ExchangeAccountState>
}

export interface CreateExchangeRequest {
  exchange_type: string // 支持的交易所："binance"、"bybit"、"okx"、"hyperliquid"、"aster"、"lighter"
  account_name: string // 用户定义的账户名称
  enabled: boolean
  api_key?: string
  secret_key?: string
  passphrase?: string
  indodax_tapi2_api_key?: string
  indodax_tapi2_secret_key?: string
  testnet?: boolean
  hyperliquid_wallet_addr?: string
  hyperliquid_unified_account?: boolean
  aster_user?: string
  aster_signer?: string
  aster_private_key?: string
  lighter_wallet_addr?: string
  lighter_private_key?: string
  lighter_api_key_private_key?: string
  lighter_api_key_index?: number
}

export interface CreateTraderRequest {
  name: string
  ai_model_id: string
  exchange_id: string
  strategy_id?: string // 策略 ID（新版本，使用已保存的策略配置）
  scan_interval_minutes?: number
  is_cross_margin?: boolean
  show_in_competition?: boolean // 是否在竞赛场展示
  // 以下字段为向后兼容而保留；新版本使用策略配置
  btc_eth_leverage?: number
  altcoin_leverage?: number
  trading_symbols?: string
  custom_prompt?: string
  override_base_prompt?: boolean
  system_prompt_template?: string
  use_ai500?: boolean
  use_oi_top?: boolean
}

export interface UpdateModelConfigRequest {
  models: {
    [key: string]: {
      enabled: boolean
      api_key: string
      custom_api_url?: string
      custom_model_name?: string
    }
  }
}

export interface UpdateExchangeConfigRequest {
  exchanges: {
    [key: string]: {
      enabled: boolean
      api_key: string
      secret_key: string
      passphrase?: string
      indodax_tapi2_api_key?: string
      indodax_tapi2_secret_key?: string
      testnet?: boolean
      // Hyperliquid 专用字段
      hyperliquid_wallet_addr?: string
      hyperliquid_unified_account?: boolean
      // Aster 专用字段
      aster_user?: string
      aster_signer?: string
      aster_private_key?: string
      // LIGHTER 专用字段
      lighter_wallet_addr?: string
      lighter_private_key?: string
      lighter_api_key_private_key?: string
      lighter_api_key_index?: number
    }
  }
}
