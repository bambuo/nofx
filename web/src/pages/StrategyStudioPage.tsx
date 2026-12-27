import { useCallback, useEffect, useMemo, useState } from 'react'
import {
  Check,
  Loader2,
  Plus,
  RefreshCw,
  Save,
  Shield,
  Sparkles,
  Trash2,
} from 'lucide-react'
import { useAuth } from '../contexts/AuthContext'
import { useLanguage } from '../contexts/LanguageContext'
import { DeepVoidBackground } from '../components/common/DeepVoidBackground'
import { api } from '../lib/api'
import { isConfirmationCancelled } from '../lib/api/confirmation'
import { confirmToast, notify } from '../lib/notify'
import type {
  AIStrategyConfig,
  CoinSourceConfig,
  IndicatorConfig,
  RiskControlConfig,
  Strategy,
  StrategyConfig,
} from '../types'
import type { MarketSymbol } from '../lib/api/data'

type SourceType = CoinSourceConfig['source_type']
type RankCategory = NonNullable<CoinSourceConfig['hyper_rank_category']>
type RankDirection = NonNullable<CoinSourceConfig['hyper_rank_direction']>

const timeframeOptions = ['5m', '15m', '30m', '1h', '4h', '1d']
const barCountOptions = [20, 30, 50]
const mainLimitOptions = [5, 10, 20, 30]
const rankLimitOptions = [3, 5, 8, 10]
const confidenceOptions = Array.from({ length: 51 }, (_, index) => 50 + index)
const maxPositionsOptions = [1, 2, 3, 4, 5]
const leverageOptions = [1, 2, 3, 5, 8, 10]
const rankCategoryOptions: RankCategory[] = [
  'all',
  'stock',
  'crypto',
  'commodity',
  'index',
  'forex',
  'pre_ipo',
]
const rankDirectionOptions: RankDirection[] = ['gainers', 'losers', 'volume']

const text = (language: string, zh: string, id: string, en: string) =>
  language === 'zh' ? zh : language === 'id' ? id : en

function getAIConfig(config: StrategyConfig): AIStrategyConfig | null {
  if (config.ai_config) return config.ai_config
  if (config.coin_source && config.indicators && config.risk_control) {
    return {
      coin_source: config.coin_source,
      indicators: config.indicators,
      risk_control: config.risk_control,
      prompt_sections: config.prompt_sections,
      custom_prompt: config.custom_prompt,
    }
  }
  return null
}

function defaultCoinSource(
  source?: Partial<CoinSourceConfig>
): CoinSourceConfig {
  const sourceType: SourceType = source?.source_type || 'hyper_main'
  return {
    source_type: sourceType,
    static_coins: source?.static_coins || [],
    excluded_coins: source?.excluded_coins || [],
    use_hyper_all: sourceType === 'hyper_all',
    use_hyper_main: sourceType === 'hyper_main',
    hyper_main_limit: source?.hyper_main_limit || 10,
    hyper_rank_category: source?.hyper_rank_category || 'all',
    hyper_rank_direction: source?.hyper_rank_direction || 'gainers',
    hyper_rank_limit: Math.min(Math.max(source?.hyper_rank_limit || 5, 1), 10),
  }
}

function defaultIndicators(
  indicators?: Partial<IndicatorConfig>
): IndicatorConfig {
  const klines = indicators?.klines || {
    primary_timeframe: '15m',
    primary_count: 30,
    enable_multi_timeframe: false,
  }
  return {
    klines: {
      primary_timeframe: klines.primary_timeframe || '15m',
      primary_count: klines.primary_count || 30,
      longer_timeframe: '',
      longer_count: 0,
      enable_multi_timeframe: false,
      selected_timeframes: [klines.primary_timeframe || '15m'],
    },
    enable_raw_klines: true,
    enable_ema: indicators?.enable_ema ?? true,
    enable_macd: indicators?.enable_macd ?? true,
    enable_rsi: indicators?.enable_rsi ?? true,
    enable_atr: indicators?.enable_atr ?? true,
    enable_boll: indicators?.enable_boll ?? true,
    enable_volume: indicators?.enable_volume ?? true,
    enable_oi: indicators?.enable_oi ?? true,
    enable_funding_rate: indicators?.enable_funding_rate ?? true,
    ema_periods: indicators?.ema_periods || [20, 50],
    rsi_periods: indicators?.rsi_periods || [7, 14],
    atr_periods: indicators?.atr_periods || [14],
    boll_periods: indicators?.boll_periods || [20],
  }
}

function defaultRisk(risk?: Partial<RiskControlConfig>): RiskControlConfig {
  return {
    max_positions: risk?.max_positions || 3,
    btc_eth_max_leverage: risk?.btc_eth_max_leverage || 10,
    altcoin_max_leverage: risk?.altcoin_max_leverage || 10,
    btc_eth_max_position_value_ratio:
      risk?.btc_eth_max_position_value_ratio || 5,
    altcoin_max_position_value_ratio:
      risk?.altcoin_max_position_value_ratio || 1,
    max_margin_usage: risk?.max_margin_usage || 0.9,
    min_position_size: risk?.min_position_size || 12,
    min_risk_reward_ratio: risk?.min_risk_reward_ratio || 3,
    min_confidence: risk?.min_confidence || 75,
    enforce_market_risk_reward: risk?.enforce_market_risk_reward ?? false,
    enforce_max_margin_usage: risk?.enforce_max_margin_usage ?? false,
    enforce_min_confidence: risk?.enforce_min_confidence ?? false,
  }
}

function simplifyConfig(
  config: StrategyConfig | null | undefined
): StrategyConfig {
  const ai = config ? getAIConfig(config) : null
  return {
    strategy_type: 'ai_trading',
    language: config?.language || 'zh',
    ai_config: {
      coin_source: defaultCoinSource(ai?.coin_source),
      indicators: defaultIndicators(ai?.indicators),
      risk_control: defaultRisk(ai?.risk_control),
      custom_prompt: ai?.custom_prompt || '',
      prompt_sections: ai?.prompt_sections,
    },
    grid_config: null,
    publish_config: config?.publish_config,
  }
}

function sourceLabel(sourceType: SourceType, language: string) {
  switch (sourceType) {
    case 'hyper_main':
      return text(
        language,
        'Hyperliquid 成交额排行',
        'Hyperliquid volume ranking',
        'Hyperliquid top by volume'
      )
    case 'hyper_rank':
      return text(
        language,
        'Hyperliquid 动态榜单',
        'Hyperliquid dynamic ranking',
        'Hyperliquid dynamic rank'
      )
    case 'hyper_all':
      return text(
        language,
        'Hyperliquid 全市场',
        'Semua pasar Hyperliquid',
        'All Hyperliquid markets'
      )
    default:
      return text(language, '固定币种', 'Koin statis', 'Static coins')
  }
}

export function StrategyStudioPage() {
  const { token } = useAuth()
  const { language } = useLanguage()
  const [strategies, setStrategies] = useState<Strategy[]>([])
  const [selectedStrategy, setSelectedStrategy] = useState<Strategy | null>(
    null
  )
  const [editingConfig, setEditingConfig] = useState<StrategyConfig | null>(
    null
  )
  const [symbols, setSymbols] = useState<MarketSymbol[]>([])
  const [coinInput, setCoinInput] = useState('')
  const [loading, setLoading] = useState(true)
  const [saving, setSaving] = useState(false)
  const [hasChanges, setHasChanges] = useState(false)

  const aiConfig = editingConfig?.ai_config || null
  const coinSource = aiConfig?.coin_source
  const indicators = aiConfig?.indicators
  const risk = aiConfig?.risk_control

  const loadStrategies = useCallback(
    async (preferredStrategyId?: string) => {
      if (!token) return
      setLoading(true)
      try {
        const result = await api.getStrategies()
        setStrategies(result)
        const next =
          (preferredStrategyId
            ? result.find((item) => item.id === preferredStrategyId)
            : null) ||
          result.find((item) => item.is_active) ||
          result[0] ||
          null
        setSelectedStrategy(next)
        setEditingConfig(next ? simplifyConfig(next.config) : null)
        setHasChanges(false)
      } catch (err) {
        notify.error(
          err instanceof Error ? err.message : 'Failed to load strategies'
        )
      } finally {
        setLoading(false)
      }
    },
    [token]
  )

  const loadSymbols = useCallback(async () => {
    try {
      const result = await api.getSymbols('hyperliquid-xyz')
      setSymbols(result.symbols || [])
    } catch {
      setSymbols([])
    }
  }, [])

  useEffect(() => {
    void loadStrategies()
    void loadSymbols()
  }, [loadStrategies, loadSymbols])

  const staticCoinSet = useMemo(
    () => new Set(coinSource?.static_coins || []),
    [coinSource?.static_coins]
  )

  const patchAI = (patch: Partial<AIStrategyConfig>) => {
    setEditingConfig((prev) => {
      const base = simplifyConfig(prev)
      return {
        ...base,
        ai_config: {
          ...base.ai_config!,
          ...patch,
        },
      }
    })
    setHasChanges(true)
  }

  const patchCoinSource = (patch: Partial<CoinSourceConfig>) => {
    patchAI({
      coin_source: defaultCoinSource({
        ...coinSource,
        ...patch,
      }),
    })
  }

  const patchIndicators = (patch: Partial<IndicatorConfig>) => {
    patchAI({
      indicators: defaultIndicators({
        ...indicators,
        ...patch,
      }),
    })
  }

  const patchRisk = (patch: Partial<RiskControlConfig>) => {
    patchAI({
      risk_control: defaultRisk({
        ...risk,
        ...patch,
      }),
    })
  }

  const setSourceType = (sourceType: SourceType) => {
    patchCoinSource({
      source_type: sourceType,
      use_hyper_all: sourceType === 'hyper_all',
      use_hyper_main: sourceType === 'hyper_main',
    })
  }

  const addStaticCoins = (raw: string) => {
    const current = coinSource?.static_coins || []
    const incoming = raw
      .split(/[\s,，;；]+/)
      .map((item) => item.trim().toUpperCase())
      .filter(Boolean)
    const merged = Array.from(new Set([...current, ...incoming])).slice(0, 10)
    patchCoinSource({ static_coins: merged })
    setCoinInput('')
  }

  const removeStaticCoin = (symbol: string) => {
    patchCoinSource({
      static_coins: (coinSource?.static_coins || []).filter(
        (item) => item !== symbol
      ),
    })
  }

  const createStrategy = async () => {
    if (!token) return
    try {
      const defaultConfig = await api.getDefaultStrategyConfig()
      const config = simplifyConfig(defaultConfig)
      const created = await api.createStrategy({
        name: text(language, 'NOFX 新策略', 'NOFX Strategi Baru', 'NOFX New Strategy'),
        description: '',
        config,
      })
      await loadStrategies(created.id)
      notify.success(
        text(language, '策略已创建', 'Strategi dibuat', 'Strategy created')
      )
    } catch (err) {
      notify.error(
        err instanceof Error ? err.message : 'Failed to create strategy'
      )
    }
  }

  const saveStrategy = async (activateAfter = false) => {
    if (!token || !selectedStrategy || !editingConfig) return
    setSaving(true)
    try {
      const config = simplifyConfig(editingConfig)
      config.language = language as 'zh' | 'en'
      await api.updateStrategy(selectedStrategy.id, {
        name: selectedStrategy.name,
        description: selectedStrategy.description,
        config,
      })
      if (activateAfter) {
        await api.activateStrategy(selectedStrategy.id)
      }
      notify.success(
        activateAfter
          ? text(
              language,
              '策略已保存并激活',
              'Strategi disimpan dan diaktifkan',
              'Strategy saved and activated'
            )
          : text(language, '策略已保存', 'Strategi disimpan', 'Strategy saved')
      )
      await loadStrategies(selectedStrategy.id)
    } catch (err) {
      notify.error(
        err instanceof Error ? err.message : 'Failed to save strategy'
      )
    } finally {
      setSaving(false)
    }
  }

  const activateStrategy = async () => {
    if (!selectedStrategy) return
    try {
      await api.activateStrategy(selectedStrategy.id)
      notify.success(
        text(language, '策略已激活', 'Strategi diaktifkan', 'Strategy activated')
      )
      await loadStrategies(selectedStrategy.id)
    } catch (err) {
      notify.error(
        err instanceof Error ? err.message : 'Failed to activate strategy'
      )
    }
  }

  const deleteStrategy = async () => {
    if (!selectedStrategy || selectedStrategy.is_active) return
    const ok = await confirmToast(
      text(language, '删除此策略？', 'Hapus strategi ini?', 'Delete this strategy?'),
      {
        title: text(language, '确认删除', 'Konfirmasi hapus', 'Confirm delete'),
        okText: text(language, '删除', 'Hapus', 'Delete'),
        cancelText: text(language, '取消', 'Batal', 'Cancel'),
      }
    )
    if (!ok) return
    try {
      await api.deleteStrategy(selectedStrategy.id)
      notify.success(
        text(language, '策略已删除', 'Strategi dihapus', 'Strategy deleted')
      )
      await loadStrategies()
    } catch (err) {
      if (isConfirmationCancelled(err)) return
      notify.error(
        err instanceof Error ? err.message : 'Failed to delete strategy'
      )
    }
  }

  const setTimeframe = (timeframe: string) => {
    patchIndicators({
      klines: {
        primary_timeframe: timeframe,
        primary_count: indicators?.klines.primary_count || 30,
        enable_multi_timeframe: false,
        selected_timeframes: [timeframe],
      },
    })
  }

  const setBarCount = (count: number) => {
    const tf = indicators?.klines.primary_timeframe || '15m'
    patchIndicators({
      klines: {
        primary_timeframe: tf,
        primary_count: count,
        enable_multi_timeframe: false,
        selected_timeframes: [tf],
      },
    })
  }

  if (loading) {
    return (
      <div className="flex min-h-[70vh] items-center justify-center">
        <Loader2 className="h-7 w-7 animate-spin text-nofx-gold" />
      </div>
    )
  }

  const indicatorToggles: Array<{
    key:
      | 'enable_ema'
      | 'enable_macd'
      | 'enable_rsi'
      | 'enable_atr'
      | 'enable_boll'
      | 'enable_volume'
      | 'enable_oi'
      | 'enable_funding_rate'
    label: string
  }> = [
    { key: 'enable_ema', label: 'EMA' },
    { key: 'enable_macd', label: 'MACD' },
    { key: 'enable_rsi', label: 'RSI' },
    { key: 'enable_atr', label: 'ATR' },
    { key: 'enable_boll', label: 'BOLL' },
    { key: 'enable_volume', label: 'Volume' },
    { key: 'enable_oi', label: 'Open Interest' },
    { key: 'enable_funding_rate', label: 'Funding Rate' },
  ]

  return (
    <DeepVoidBackground className="min-h-[calc(100vh-64px)] bg-nofx-bg">
      <div className="border-b border-[rgba(26,24,19,0.14)] bg-nofx-bg/75 px-5 py-4 backdrop-blur">
        <div className="flex items-center justify-between gap-4">
          <div>
            <h1 className="text-xl font-semibold text-nofx-text">
              {text(language, '策略工作室', 'Studio Strategi', 'Strategy Studio')}
            </h1>
            <p className="mt-1 text-sm text-nofx-text-muted">
              {text(
                language,
                '选择币种范围、K 线与风控参数，由 AI 在策略约束下自主决策。',
                'Pilih universe koin, K-line, dan parameter risiko; AI memutuskan di bawah batasan strategi.',
                'Choose the coin universe, candles and risk parameters; the AI decides within the strategy constraints.'
              )}
            </p>
          </div>
          <button
            type="button"
            onClick={createStrategy}
            className="inline-flex items-center gap-2 rounded-lg border border-[rgba(26,24,19,0.14)] bg-nofx-bg-lighter px-3 py-2 text-sm font-semibold text-nofx-text hover:border-nofx-gold/50"
          >
            <Plus className="h-4 w-4" />
            {text(language, '新建策略', 'Strategi baru', 'New strategy')}
          </button>
        </div>
      </div>

      <div className="grid min-h-[calc(100vh-137px)] grid-cols-1 lg:grid-cols-[260px_1fr]">
        <aside className="border-b border-r border-[rgba(26,24,19,0.14)] bg-nofx-bg-deeper p-3 lg:border-b-0">
          <div className="mb-2 px-2 text-xs font-medium uppercase tracking-wide text-nofx-text-muted">
            {text(language, '我的策略', 'Strategi Saya', 'My strategies')}
          </div>
          <div className="space-y-2">
            {strategies.map((strategy) => (
              <button
                key={strategy.id}
                type="button"
                onClick={() => {
                  setSelectedStrategy(strategy)
                  setEditingConfig(simplifyConfig(strategy.config))
                  setHasChanges(false)
                }}
                className={`w-full rounded-lg border px-3 py-3 text-left transition ${
                  selectedStrategy?.id === strategy.id
                    ? 'border-nofx-gold bg-nofx-gold/10'
                    : 'border-[rgba(26,24,19,0.14)] bg-nofx-bg-lighter hover:border-[rgba(26,24,19,0.24)]'
                }`}
              >
                <div className="flex items-center justify-between gap-2">
                  <span className="line-clamp-2 text-sm font-medium text-nofx-text">
                    {strategy.name}
                  </span>
                  {strategy.is_active ? (
                    <span className="rounded bg-nofx-success/15 px-1.5 py-0.5 text-[10px] text-nofx-success">
                      {text(language, '活跃', 'Aktif', 'Active')}
                    </span>
                  ) : null}
                </div>
                {strategy.description ? (
                  <div className="mt-1 line-clamp-2 text-xs text-nofx-text-muted">
                    {strategy.description}
                  </div>
                ) : null}
              </button>
            ))}
            {strategies.length === 0 ? (
              <div className="rounded-lg border border-dashed border-[rgba(26,24,19,0.14)] px-3 py-4 text-xs text-nofx-text-muted">
                {text(
                  language,
                  '暂无策略，点击右上角新建。',
                  'Belum ada strategi. Klik baru di kanan atas.',
                  'No strategies yet. Create one above.'
                )}
              </div>
            ) : null}
          </div>
        </aside>

        <main className="overflow-y-auto p-5">
          {selectedStrategy && aiConfig && coinSource && indicators && risk ? (
            <div className="mx-auto max-w-5xl space-y-4">
              <section className="rounded-lg border border-[rgba(26,24,19,0.14)] bg-nofx-bg-lighter p-4">
                <div className="flex flex-wrap items-start justify-between gap-4">
                  <div className="min-w-0 flex-1 space-y-2">
                    <input
                      value={selectedStrategy.name}
                      onChange={(event) => {
                        setSelectedStrategy({
                          ...selectedStrategy,
                          name: event.target.value,
                        })
                        setHasChanges(true)
                      }}
                      className="w-full bg-transparent text-lg font-semibold text-nofx-text outline-none"
                    />
                    <input
                      value={selectedStrategy.description || ''}
                      onChange={(event) => {
                        setSelectedStrategy({
                          ...selectedStrategy,
                          description: event.target.value,
                        })
                        setHasChanges(true)
                      }}
                      placeholder={text(
                        language,
                        '一句话策略说明',
                        'Catatan strategi satu baris',
                        'One-line strategy note'
                      )}
                      className="w-full bg-transparent text-sm text-nofx-text-muted outline-none placeholder:text-nofx-text-muted/50"
                    />
                    {hasChanges ? (
                      <div className="text-xs text-nofx-gold">
                        {text(language, '未保存的更改', 'Perubahan belum disimpan', 'Unsaved changes')}
                      </div>
                    ) : null}
                  </div>
                  <div className="flex flex-wrap gap-2">
                    <button
                      type="button"
                      onClick={() => saveStrategy(true)}
                      disabled={saving}
                      className="inline-flex items-center gap-2 rounded-lg bg-nofx-success px-3 py-2 text-sm font-semibold text-nofx-bg disabled:cursor-not-allowed disabled:opacity-45"
                    >
                      {saving ? (
                        <Loader2 className="h-4 w-4 animate-spin" />
                      ) : (
                        <Check className="h-4 w-4" />
                      )}
                      {text(language, '保存并使用', 'Simpan dan gunakan', 'Save and use')}
                    </button>
                    <button
                      type="button"
                      onClick={() => saveStrategy()}
                      disabled={saving || !hasChanges}
                      className="inline-flex items-center gap-2 rounded-lg bg-nofx-gold px-3 py-2 text-sm font-semibold text-nofx-bg disabled:cursor-not-allowed disabled:opacity-45"
                    >
                      <Save className="h-4 w-4" />
                      {text(language, '保存', 'Simpan', 'Save')}
                    </button>
                    {!selectedStrategy.is_active ? (
                      <button
                        type="button"
                        onClick={activateStrategy}
                        className="inline-flex items-center gap-2 rounded-lg border border-nofx-success/30 bg-nofx-success/10 px-3 py-2 text-sm text-nofx-success hover:bg-nofx-success/15"
                      >
                        <Check className="h-4 w-4" />
                        {text(language, '仅激活', 'Aktifkan saja', 'Activate only')}
                      </button>
                    ) : null}
                    {!selectedStrategy.is_active ? (
                      <button
                        type="button"
                        onClick={deleteStrategy}
                        className="inline-flex items-center gap-2 rounded-lg border border-nofx-danger/25 bg-nofx-danger/10 px-3 py-2 text-sm text-nofx-danger hover:bg-nofx-danger/15"
                      >
                        <Trash2 className="h-4 w-4" />
                        {text(language, '删除', 'Hapus', 'Delete')}
                      </button>
                    ) : null}
                  </div>
                </div>
              </section>

              <section className="rounded-lg border border-[rgba(26,24,19,0.14)] bg-nofx-bg-lighter p-4">
                <div className="mb-4 flex items-center gap-2 text-sm font-semibold text-nofx-text">
                  <Sparkles className="h-4 w-4 text-nofx-gold" />
                  {text(language, '币种范围', 'Universe koin', 'Coin universe')}
                </div>
                <div className="grid gap-2 sm:grid-cols-2 lg:grid-cols-4">
                  {(
                    ['hyper_main', 'hyper_rank', 'hyper_all', 'static'] as SourceType[]
                  ).map((sourceType) => (
                    <button
                      key={sourceType}
                      type="button"
                      onClick={() => setSourceType(sourceType)}
                      className={`rounded-lg border p-3 text-left text-sm transition ${
                        coinSource.source_type === sourceType
                          ? 'border-nofx-gold bg-nofx-gold/10 text-nofx-gold'
                          : 'border-[rgba(26,24,19,0.14)] bg-nofx-bg-deeper text-nofx-text-muted hover:text-nofx-text'
                      }`}
                    >
                      {sourceLabel(sourceType, language)}
                    </button>
                  ))}
                </div>

                {coinSource.source_type === 'hyper_main' ? (
                  <div className="mt-4 flex flex-wrap items-center gap-3">
                    <span className="text-xs text-nofx-text-muted">
                      {text(language, '取成交额 Top N', 'Ambil volume Top N', 'Top N by 24h volume')}
                    </span>
                    <select
                      value={coinSource.hyper_main_limit || 10}
                      onChange={(event) =>
                        patchCoinSource({
                          hyper_main_limit: Number(event.target.value),
                        })
                      }
                      className="rounded-lg border border-[rgba(26,24,19,0.14)] bg-nofx-bg px-3 py-2 text-sm text-nofx-text"
                    >
                      {mainLimitOptions.map((value) => (
                        <option key={value} value={value}>
                          {value}
                        </option>
                      ))}
                    </select>
                  </div>
                ) : null}

                {coinSource.source_type === 'hyper_rank' ? (
                  <div className="mt-4 grid gap-3 sm:grid-cols-3">
                    <label className="space-y-1">
                      <span className="text-xs text-nofx-text-muted">
                        {text(language, '分类', 'Kategori', 'Category')}
                      </span>
                      <select
                        value={coinSource.hyper_rank_category || 'all'}
                        onChange={(event) =>
                          patchCoinSource({
                            hyper_rank_category: event.target.value as RankCategory,
                          })
                        }
                        className="w-full rounded-lg border border-[rgba(26,24,19,0.14)] bg-nofx-bg px-3 py-2 text-sm text-nofx-text"
                      >
                        {rankCategoryOptions.map((value) => (
                          <option key={value} value={value}>
                            {value}
                          </option>
                        ))}
                      </select>
                    </label>
                    <label className="space-y-1">
                      <span className="text-xs text-nofx-text-muted">
                        {text(language, '方向', 'Arah', 'Direction')}
                      </span>
                      <select
                        value={coinSource.hyper_rank_direction || 'gainers'}
                        onChange={(event) =>
                          patchCoinSource({
                            hyper_rank_direction:
                              event.target.value as RankDirection,
                          })
                        }
                        className="w-full rounded-lg border border-[rgba(26,24,19,0.14)] bg-nofx-bg px-3 py-2 text-sm text-nofx-text"
                      >
                        {rankDirectionOptions.map((value) => (
                          <option key={value} value={value}>
                            {value}
                          </option>
                        ))}
                      </select>
                    </label>
                    <label className="space-y-1">
                      <span className="text-xs text-nofx-text-muted">
                        {text(language, '数量', 'Jumlah', 'Count')}
                      </span>
                      <select
                        value={coinSource.hyper_rank_limit || 5}
                        onChange={(event) =>
                          patchCoinSource({
                            hyper_rank_limit: Number(event.target.value),
                          })
                        }
                        className="w-full rounded-lg border border-[rgba(26,24,19,0.14)] bg-nofx-bg px-3 py-2 text-sm text-nofx-text"
                      >
                        {rankLimitOptions.map((value) => (
                          <option key={value} value={value}>
                            {value}
                          </option>
                        ))}
                      </select>
                    </label>
                  </div>
                ) : null}

                {coinSource.source_type === 'static' ? (
                  <div className="mt-4 space-y-3">
                    <div className="flex flex-wrap gap-2">
                      {(coinSource.static_coins || []).map((symbol) => (
                        <button
                          key={symbol}
                          type="button"
                          onClick={() => removeStaticCoin(symbol)}
                          className="inline-flex items-center gap-1 rounded-full border border-nofx-gold/40 bg-nofx-gold/10 px-2 py-1 font-mono text-xs text-nofx-gold"
                        >
                          {symbol} ×
                        </button>
                      ))}
                    </div>
                    <div className="flex flex-wrap gap-2">
                      <input
                        value={coinInput}
                        onChange={(event) => setCoinInput(event.target.value)}
                        onKeyDown={(event) => {
                          if (event.key === 'Enter') {
                            event.preventDefault()
                            addStaticCoins(coinInput)
                          }
                        }}
                        placeholder={text(
                          language,
                          '输入币种，如 BTCUSDT, ETHUSDT, xyz:NVDA（最多 10 个）',
                          'Masukkan simbol, mis. BTCUSDT, ETHUSDT, xyz:NVDA (maks 10)',
                          'Enter symbols like BTCUSDT, ETHUSDT, xyz:NVDA (max 10)'
                        )}
                        className="min-w-[260px] flex-1 rounded-lg border border-[rgba(26,24,19,0.14)] bg-nofx-bg px-3 py-2 font-mono text-sm text-nofx-text outline-none"
                      />
                      <button
                        type="button"
                        onClick={() => addStaticCoins(coinInput)}
                        className="rounded-lg border border-[rgba(26,24,19,0.14)] bg-nofx-bg-deeper px-3 py-2 text-sm text-nofx-text-muted hover:text-nofx-text"
                      >
                        {text(language, '添加', 'Tambah', 'Add')}
                      </button>
                    </div>
                    {symbols.length > 0 ? (
                      <div className="flex flex-wrap gap-2">
                        {symbols.slice(0, 24).map((item) => {
                          const sym = item.symbol.toUpperCase()
                          const active = staticCoinSet.has(sym)
                          return (
                            <button
                              key={sym}
                              type="button"
                              onClick={() =>
                                active
                                  ? removeStaticCoin(sym)
                                  : addStaticCoins(sym)
                              }
                              className={`rounded-lg border px-2 py-1 font-mono text-[11px] ${
                                active
                                  ? 'border-nofx-gold bg-nofx-gold/10 text-nofx-gold'
                                  : 'border-[rgba(26,24,19,0.14)] text-nofx-text-muted hover:text-nofx-text'
                              }`}
                            >
                              {sym}
                            </button>
                          )
                        })}
                      </div>
                    ) : null}
                  </div>
                ) : null}
              </section>

              <section className="rounded-lg border border-[rgba(26,24,19,0.14)] bg-nofx-bg-lighter p-4">
                <div className="mb-4 flex items-center gap-2 text-sm font-semibold text-nofx-text">
                  <Sparkles className="h-4 w-4 text-nofx-gold" />
                  {text(language, '原始 K 线', 'Candle mentah', 'Raw candles')}
                </div>
                <div className="space-y-4">
                  <div>
                    <div className="mb-2 text-xs text-nofx-text-muted">
                      {text(language, '时间周期', 'Jangka waktu', 'Timeframe')}
                    </div>
                    <div className="flex flex-wrap gap-2">
                      {timeframeOptions.map((timeframe) => (
                        <button
                          key={timeframe}
                          type="button"
                          onClick={() => setTimeframe(timeframe)}
                          className={`rounded-lg border px-3 py-2 text-sm ${
                            indicators.klines.primary_timeframe === timeframe
                              ? 'border-nofx-gold bg-nofx-gold/10 text-nofx-gold'
                              : 'border-[rgba(26,24,19,0.14)] text-nofx-text-muted hover:text-nofx-text'
                          }`}
                        >
                          {timeframe}
                        </button>
                      ))}
                    </div>
                  </div>
                  <div>
                    <div className="mb-2 text-xs text-nofx-text-muted">
                      {text(language, 'K 线数量', 'Jumlah bar', 'Bars')}
                    </div>
                    <div className="flex flex-wrap gap-2">
                      {barCountOptions.map((count) => (
                        <button
                          key={count}
                          type="button"
                          onClick={() => setBarCount(count)}
                          className={`rounded-lg border px-3 py-2 text-sm ${
                            indicators.klines.primary_count === count
                              ? 'border-nofx-gold bg-nofx-gold/10 text-nofx-gold'
                              : 'border-[rgba(26,24,19,0.14)] text-nofx-text-muted hover:text-nofx-text'
                          }`}
                        >
                          {count}
                        </button>
                      ))}
                    </div>
                  </div>
                  <div>
                    <div className="mb-2 text-xs text-nofx-text-muted">
                      {text(language, '技术指标', 'Indikator', 'Indicators')}
                    </div>
                    <div className="flex flex-wrap gap-2">
                      {indicatorToggles.map((item) => {
                        const enabled = Boolean(indicators[item.key])
                        return (
                          <button
                            key={item.key}
                            type="button"
                            onClick={() =>
                              patchIndicators({ [item.key]: !enabled })
                            }
                            className={`rounded-lg border px-3 py-2 text-sm ${
                              enabled
                                ? 'border-nofx-gold bg-nofx-gold/10 text-nofx-gold'
                                : 'border-[rgba(26,24,19,0.14)] text-nofx-text-muted hover:text-nofx-text'
                            }`}
                          >
                            {item.label}
                          </button>
                        )
                      })}
                    </div>
                  </div>
                </div>
              </section>

              <section className="rounded-lg border border-[rgba(26,24,19,0.14)] bg-nofx-bg-lighter p-4">
                <div className="mb-4 flex items-center gap-2 text-sm font-semibold text-nofx-text">
                  <Shield className="h-4 w-4 text-nofx-success" />
                  {text(language, '交易参数', 'Parameter trading', 'Trading parameters')}
                </div>
                <div className="grid gap-4 sm:grid-cols-3">
                  <label className="space-y-2">
                    <span className="text-xs text-nofx-text-muted">
                      {text(language, '最大持仓数', 'Posisi maks', 'Max positions')}
                    </span>
                    <select
                      value={risk.max_positions}
                      onChange={(event) =>
                        patchRisk({
                          max_positions: Number(event.target.value),
                        })
                      }
                      className="w-full rounded-lg border border-[rgba(26,24,19,0.14)] bg-nofx-bg px-3 py-2 text-sm text-nofx-text"
                    >
                      {maxPositionsOptions.map((value) => (
                        <option key={value} value={value}>
                          {value}
                        </option>
                      ))}
                    </select>
                  </label>
                  <label className="space-y-2">
                    <span className="text-xs text-nofx-text-muted">
                      {text(language, '最大杠杆', 'Leverage maks', 'Max leverage')}
                    </span>
                    <select
                      value={risk.altcoin_max_leverage}
                      onChange={(event) => {
                        const value = Number(event.target.value)
                        patchRisk({
                          btc_eth_max_leverage: value,
                          altcoin_max_leverage: value,
                        })
                      }}
                      className="w-full rounded-lg border border-[rgba(26,24,19,0.14)] bg-nofx-bg px-3 py-2 text-sm text-nofx-text"
                    >
                      {leverageOptions.map((value) => (
                        <option key={value} value={value}>
                          {value}x
                        </option>
                      ))}
                    </select>
                  </label>
                  <label className="space-y-2">
                    <span className="text-xs text-nofx-text-muted">
                      {text(language, '入场置信度', 'Keyakinan masuk', 'Entry confidence')}
                    </span>
                    <select
                      value={risk.min_confidence}
                      onChange={(event) =>
                        patchRisk({
                          min_confidence: Number(event.target.value),
                        })
                      }
                      className="w-full rounded-lg border border-[rgba(26,24,19,0.14)] bg-nofx-bg px-3 py-2 text-sm text-nofx-text"
                    >
                      {confidenceOptions.map((value) => (
                        <option key={value} value={value}>
                          {value}%
                        </option>
                      ))}
                    </select>
                  </label>
                </div>
                <div className="mt-5 grid gap-4 border-t border-[rgba(26,24,19,0.14)] pt-4 sm:grid-cols-2">
                  <label className="space-y-2 text-xs text-nofx-text-muted">
                    <span>{text(language, '最低真实行情盈亏比', 'Rasio imbal hasil/risiko minimum', 'Minimum market reward-to-risk ratio')}</span>
                    <input
                      key={risk.min_risk_reward_ratio}
                      type="number"
                      min={1}
                      max={10}
                      step="any"
                      defaultValue={risk.min_risk_reward_ratio}
                      onBlur={(event) => {
                        const input = event.currentTarget
                        if (!input.value || !input.validity.valid) {
                          input.value = String(risk.min_risk_reward_ratio)
                          return
                        }
                        patchRisk({ min_risk_reward_ratio: input.valueAsNumber })
                      }}
                      className="w-full rounded-lg border border-[rgba(26,24,19,0.14)] bg-nofx-bg px-3 py-2 text-sm text-nofx-text"
                    />
                  </label>
                  <label className="space-y-2 text-xs text-nofx-text-muted">
                    <span>{text(language, '最大保证金利用率（%）', 'Penggunaan margin maksimum (%)', 'Maximum margin usage (%)')}</span>
                    <input
                      key={risk.max_margin_usage}
                      type="number"
                      min={10}
                      max={100}
                      step="any"
                      defaultValue={Number((risk.max_margin_usage * 100).toPrecision(12))}
                      onBlur={(event) => {
                        const input = event.currentTarget
                        if (!input.value || !input.validity.valid) {
                          input.value = String(Number((risk.max_margin_usage * 100).toPrecision(12)))
                          return
                        }
                        patchRisk({ max_margin_usage: input.valueAsNumber / 100 })
                      }}
                      className="w-full rounded-lg border border-[rgba(26,24,19,0.14)] bg-nofx-bg px-3 py-2 text-sm text-nofx-text"
                    />
                  </label>
                </div>
                <div className="mt-4 grid gap-4 sm:grid-cols-3">
                  {([
                    ['enforce_market_risk_reward', text(language, '真实行情盈亏比', 'Rasio imbal hasil/risiko', 'Market reward-to-risk')],
                    ['enforce_max_margin_usage', text(language, '保证金利用率', 'Penggunaan margin', 'Margin usage')],
                    ['enforce_min_confidence', text(language, '最低 AI 置信度', 'Keyakinan AI minimum', 'Minimum AI confidence')],
                  ] as const).map(([field, label]) => (
                    <label key={field} className="space-y-2 text-xs text-nofx-text-muted">
                      <span>{label}</span>
                      <select
                        value={risk[field] ? 'enforce' : 'observe'}
                        onChange={(event) => patchRisk({ [field]: event.target.value === 'enforce' })}
                        className="w-full rounded-lg border border-[rgba(26,24,19,0.14)] bg-nofx-bg px-3 py-2 text-sm text-nofx-text"
                      >
                        <option value="observe">{text(language, '观察', 'Pantau', 'Observe')}</option>
                        <option value="enforce">{text(language, '强制执行', 'Terapkan', 'Enforce')}</option>
                      </select>
                    </label>
                  ))}
                </div>
                <p className="mt-3 text-xs text-nofx-text-muted">
                  {text(language, '强制模式会拦截不符合阈值的开仓。交易所无法提供可信保证金数据时，强制保证金规则会拦截开仓。', 'Mode penegakan memblokir pembukaan posisi yang melanggar batas. Aturan margin juga memblokir saat data margin yang tepercaya tidak tersedia.', 'Enforced rules block entries that breach a threshold. The enforced margin rule also blocks entries when reliable margin data is unavailable.')}
                </p>
              </section>

              <section className="rounded-lg border border-[rgba(26,24,19,0.14)] bg-nofx-bg-lighter p-4">
                <div className="mb-2 text-sm font-semibold text-nofx-text">
                  {text(language, '策略说明', 'Catatan strategi', 'Strategy note')}
                </div>
                <textarea
                  value={aiConfig.custom_prompt || ''}
                  onChange={(event) =>
                    patchAI({ custom_prompt: event.target.value })
                  }
                  placeholder={text(
                    language,
                    '例如：只做趋势清晰的行情；信号冲突时观望。',
                    'Contoh: hanya trading tren yang jelas; tunggu saat sinyal bertentangan.',
                    'Example: only trade clean trends; wait when signals conflict.'
                  )}
                  className="h-28 w-full resize-none rounded-lg border border-[rgba(26,24,19,0.14)] bg-nofx-bg px-3 py-2 text-sm text-nofx-text outline-none placeholder:text-nofx-text-muted/50"
                />
              </section>
            </div>
          ) : (
            <div className="flex h-full min-h-[50vh] flex-col items-center justify-center gap-3">
              <button
                type="button"
                onClick={createStrategy}
                className="inline-flex items-center gap-2 rounded-lg bg-nofx-gold px-4 py-2 text-sm font-semibold text-nofx-bg hover:bg-nofx-gold-highlight"
              >
                <Plus className="h-4 w-4" />
                {text(language, '创建第一个策略', 'Buat strategi pertama', 'Create your first strategy')}
              </button>
              <button
                type="button"
                onClick={() => loadStrategies()}
                className="inline-flex items-center gap-1.5 text-xs text-nofx-text-muted hover:text-nofx-text"
              >
                <RefreshCw className="h-3 w-3" />
                {text(language, '刷新', 'Segarkan', 'Refresh')}
              </button>
            </div>
          )}
        </main>
      </div>
    </DeepVoidBackground>
  )
}

export default StrategyStudioPage
