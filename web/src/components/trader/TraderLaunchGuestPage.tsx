import { Link } from 'react-router-dom'
import {
  ArrowRight,
  CheckCircle2,
  Download,
  ExternalLink,
  KeyRound,
  ShieldCheck,
  Wallet,
  Zap,
  type LucideIcon,
} from 'lucide-react'
import { ROUTES } from '../../router/paths'
import { useLanguage } from '../../contexts/LanguageContext'

type SetupStep = {
  title: string
  detail: string
  icon: LucideIcon
  action: string
  to?: string
  href?: string
  returnUrl?: string
}

function t3(lang: string, zh: string, id: string, en: string) {
  return lang === 'zh' ? zh : lang === 'id' ? id : en
}

const setupStepsZh: SetupStep[] = [
  {
    title: '创建 NOFX 账户',
    detail: '注册后进入交易终端，统一管理模型、交易所、策略和交易者。',
    icon: KeyRound,
    action: '创建账户',
    to: ROUTES.register,
  },
  {
    title: '配置 AI 模型',
    detail: '填入你自己的模型 API Key（DeepSeek、OpenAI、Claude、Qwen、Gemini、Grok、Kimi 或 MiniMax）。',
    icon: Zap,
    action: '配置模型',
    to: ROUTES.login,
    returnUrl: `${ROUTES.traders}`,
  },
  {
    title: '连接交易所',
    detail: '支持 Binance、Bybit、OKX、Bitget、Gate、KuCoin、Hyperliquid、Aster、Lighter 等交易所。',
    icon: Wallet,
    action: '连接交易所',
    to: ROUTES.login,
    returnUrl: `${ROUTES.traders}?setup=hyperliquid`,
  },
  {
    title: '选择策略并启动',
    detail: '在策略工作室选择币种范围与风控参数，然后创建并启动你的 AI 交易者。',
    icon: ShieldCheck,
    action: '打开终端',
    to: ROUTES.login,
    returnUrl: `${ROUTES.traders}`,
  },
]

const setupStepsId: SetupStep[] = [
  {
    title: 'Buat akun NOFX',
    detail: 'Setelah mendaftar, buka terminal trading untuk mengelola model, bursa, strategi, dan trader di satu tempat.',
    icon: KeyRound,
    action: 'Buat akun',
    to: ROUTES.register,
  },
  {
    title: 'Konfigurasi model AI',
    detail: 'Masukkan API Key model Anda sendiri (DeepSeek, OpenAI, Claude, Qwen, Gemini, Grok, Kimi, atau MiniMax).',
    icon: Zap,
    action: 'Konfigurasi model',
    to: ROUTES.login,
    returnUrl: `${ROUTES.traders}`,
  },
  {
    title: 'Hubungkan bursa',
    detail: 'Mendukung Binance, Bybit, OKX, Bitget, Gate, KuCoin, Hyperliquid, Aster, Lighter, dan lainnya.',
    icon: Wallet,
    action: 'Hubungkan bursa',
    to: ROUTES.login,
    returnUrl: `${ROUTES.traders}?setup=hyperliquid`,
  },
  {
    title: 'Pilih strategi dan mulai',
    detail: 'Atur universe koin dan risiko di Strategy Studio, lalu buat dan jalankan trader AI Anda.',
    icon: ShieldCheck,
    action: 'Buka terminal',
    to: ROUTES.login,
    returnUrl: `${ROUTES.traders}`,
  },
]

const setupStepsEn: SetupStep[] = [
  {
    title: 'Create your NOFX account',
    detail: 'Sign up to open the trading terminal where models, exchanges, strategies and traders live in one place.',
    icon: KeyRound,
    action: 'Create account',
    to: ROUTES.register,
  },
  {
    title: 'Configure your AI model',
    detail: 'Add your own model API key (DeepSeek, OpenAI, Claude, Qwen, Gemini, Grok, Kimi or MiniMax).',
    icon: Zap,
    action: 'Configure model',
    to: ROUTES.login,
    returnUrl: `${ROUTES.traders}`,
  },
  {
    title: 'Connect your exchange',
    detail: 'Supports Binance, Bybit, OKX, Bitget, Gate, KuCoin, Hyperliquid, Aster, Lighter and more.',
    icon: Wallet,
    action: 'Connect exchange',
    to: ROUTES.login,
    returnUrl: `${ROUTES.traders}?setup=hyperliquid`,
  },
  {
    title: 'Pick a strategy and launch',
    detail: 'Choose the coin universe and risk controls in Strategy Studio, then create and start your AI trader.',
    icon: ShieldCheck,
    action: 'Open terminal',
    to: ROUTES.login,
    returnUrl: `${ROUTES.traders}`,
  },
]

const pipeline = [
  'Builds the candidate universe from your strategy: static coins, Hyperliquid top-volume markets, dynamic rankings or all markets.',
  'Fetches multi-timeframe K-lines, indicators, open interest and funding data for every candidate.',
  'The AI decides entries, exits and sizing under code-enforced risk controls, then executes and logs every cycle.',
]

const pipelineZh = [
  '按策略构建候选币种池：固定币种、Hyperliquid 成交额排行、动态榜单或全市场。',
  '抓取每个候选品种的多周期 K 线、技术指标、持仓量与资金费率数据。',
  'AI 在代码强制的风控约束下决定开平仓与仓位大小，并逐周期执行与记录。',
]

const pipelineId = [
  'Membangun universe kandidat dari strategi Anda: koin statis, pasar volume tertinggi Hyperliquid, peringkat dinamis, atau semua pasar.',
  'Mengambil K-line multi-timeframe, indikator, open interest, dan funding untuk setiap kandidat.',
  'AI memutuskan entri, keluar, dan ukuran posisi di bawah kontrol risiko yang ditegakkan kode, lalu mengeksekusi dan mencatat setiap siklus.',
]

export function TraderLaunchGuestPage() {
  const { language } = useLanguage()
  const setupSteps = language === 'zh' ? setupStepsZh : language === 'id' ? setupStepsId : setupStepsEn
  const steps = language === 'zh' ? pipelineZh : language === 'id' ? pipelineId : pipeline

  return (
    <div className="min-h-[calc(100vh-4rem)] overflow-hidden bg-nofx-bg px-4 py-10 md:px-8">
      <div className="mx-auto flex w-full max-w-7xl flex-col gap-8">
        <section className="grid gap-8 rounded-2xl border border-nofx-gold/20 bg-nofx-bg-lighter p-6 md:p-8 xl:grid-cols-[1.02fr_0.98fr]">
          <div className="flex flex-col justify-center">
            <div className="mb-5 inline-flex w-fit items-center gap-2 rounded-full border border-nofx-gold/25 bg-nofx-gold/10 px-3 py-1 text-[11px] font-semibold uppercase tracking-[0.2em] text-nofx-gold">
              <ShieldCheck className="h-3.5 w-3.5" />
              NOFX Terminal
            </div>
            <h1 className="max-w-3xl text-4xl font-bold tracking-tight text-nofx-text md:text-5xl">
              {t3(language, '四个步骤，启动你的 AI 交易者。', 'Empat langkah untuk meluncurkan trader AI Anda.', 'Four setup steps. Then your AI trader runs.')}
            </h1>
            <p className="mt-5 max-w-2xl text-base leading-7 text-nofx-text-muted">
              {t3(language, 'NOFX 把行情研究、策略配置、AI 决策、下单执行和持仓监控整合在一个工作台里。你自带模型 API Key 和交易所账户，策略与风控由终端统一管理。', 'NOFX menyatukan riset pasar, konfigurasi strategi, keputusan AI, eksekusi order, dan pemantauan posisi dalam satu workspace. Anda membawa API Key model dan akun bursa sendiri; strategi dan risiko dikelola terminal.', 'NOFX brings market research, strategy configuration, AI decisions, order execution and position monitoring into one workspace. You bring your own model API key and exchange account; strategies and risk controls are managed by the terminal.')}
            </p>
            <div className="mt-7 flex flex-col gap-3 sm:flex-row">
              <Link
                to={ROUTES.login}
                className="inline-flex items-center justify-center gap-2 rounded-xl bg-nofx-gold px-5 py-3 text-sm font-bold text-white transition hover:bg-nofx-gold/90"
              >
                {t3(language, '开始设置', 'Mulai pengaturan', 'Start setup')}
                <ArrowRight className="h-4 w-4" />
              </Link>
              <Link
                to={ROUTES.register}
                className="inline-flex items-center justify-center rounded-xl border border-nofx-gold/20 bg-nofx-bg-deeper px-5 py-3 text-sm font-semibold text-nofx-text transition hover:border-nofx-gold/40 hover:bg-nofx-bg-deeper"
              >
                {t3(language, '创建账户', 'Buat akun', 'Create account')}
              </Link>
            </div>
          </div>

          <div className="grid gap-3 sm:grid-cols-2">
            {setupSteps.map((step, index) => {
              const Icon = step.icon
              const cardClass =
                'group rounded-xl border border-nofx-gold/20 bg-nofx-bg-deeper p-4 text-left transition hover:border-nofx-gold/35 hover:bg-nofx-gold/[0.06]'
              const content = (
                <>
                  <div className="mb-4 flex items-center justify-between">
                    <div className="flex h-10 w-10 items-center justify-center rounded-xl border border-nofx-gold/20 bg-nofx-gold/10 text-nofx-gold">
                      <Icon className="h-4 w-4" />
                    </div>
                    <span className="font-mono text-xs text-nofx-text-muted">
                      0{index + 1}
                    </span>
                  </div>
                  <h2 className="text-base font-semibold text-nofx-text">
                    {step.title}
                  </h2>
                  <p className="mt-2 text-sm leading-6 text-nofx-text-muted">
                    {step.detail}
                  </p>
                  <div className="mt-4 inline-flex items-center gap-2 text-xs font-bold text-nofx-gold transition group-hover:text-nofx-gold/80">
                    {step.action}
                    {step.href ? (
                      <ExternalLink className="h-3.5 w-3.5" />
                    ) : (
                      <ArrowRight className="h-3.5 w-3.5" />
                    )}
                  </div>
                </>
              )

              if (step.href) {
                return (
                  <a
                    key={step.title}
                    href={step.href}
                    target="_blank"
                    rel="noreferrer"
                    className={cardClass}
                  >
                    {content}
                  </a>
                )
              }

              return (
                <Link
                  key={step.title}
                  to={step.to || ROUTES.login}
                  onClick={() => {
                    if (step.returnUrl) {
                      sessionStorage.setItem('returnUrl', step.returnUrl)
                    }
                  }}
                  className={cardClass}
                >
                  {content}
                </Link>
              )
            })}
          </div>
        </section>

        <section className="grid gap-5 rounded-2xl border border-nofx-gold/20 bg-nofx-bg-lighter p-5 md:grid-cols-[0.78fr_1.22fr] md:p-6">
          <div>
            <div className="text-sm font-semibold uppercase tracking-[0.18em] text-nofx-gold">
              {t3(language, '还没有交易钱包？', 'Belum punya dompet trading?', 'No trading wallet yet?')}
            </div>
            <p className="mt-3 text-sm leading-6 text-nofx-text-muted">
              {t3(language, '连接 Hyperliquid 时，在 Hyperliquid 生成并授权 API Wallet（Agent），然后在交易所配置中填入主钱包地址与 Agent 私钥，资金保留在你的 Hyperliquid 账户中。', 'Untuk menghubungkan Hyperliquid, buat dan otorisasi API Wallet (Agent) di sana, lalu masukkan alamat wallet utama dan private key Agent di pengaturan bursa. Dana tetap di akun Hyperliquid Anda.', 'To connect Hyperliquid, create and authorize an API Wallet (Agent) there, then enter your main wallet address and the Agent private key in the exchange settings. Funds stay in your Hyperliquid account.')}
            </p>
          </div>
          <div className="grid gap-3 lg:grid-cols-3">
            <a
              href="https://rabby.io/"
              target="_blank"
              rel="noreferrer"
              className="group rounded-xl border border-nofx-gold/20 bg-nofx-bg-deeper p-4 transition hover:border-nofx-gold/30 hover:bg-nofx-gold/[0.06]"
            >
              <Download className="mb-3 h-4 w-4 text-nofx-gold" />
              <div className="font-semibold text-nofx-text">{t3(language, '安装 Rabby', 'Instal Rabby', 'Install Rabby')}</div>
              <p className="mt-2 text-sm leading-6 text-nofx-text-muted">
                {t3(language, '在连接 Hyperliquid 前创建或导入 EVM 钱包。', 'Buat atau impor dompet EVM sebelum menghubungkan ke Hyperliquid.', 'Create or import an EVM wallet before connecting to Hyperliquid.')}
              </p>
            </a>
            <a
              href="https://metamask.io/download/"
              target="_blank"
              rel="noreferrer"
              className="group rounded-xl border border-nofx-gold/20 bg-nofx-bg-deeper p-4 transition hover:border-nofx-gold/30 hover:bg-nofx-gold/[0.06]"
            >
              <ExternalLink className="mb-3 h-4 w-4 text-nofx-gold" />
              <div className="font-semibold text-nofx-text">MetaMask</div>
              <p className="mt-2 text-sm leading-6 text-nofx-text-muted">
                {t3(language, '已经在用 MetaMask？解锁后继续在 NOFX 中设置。', 'Sudah menggunakan MetaMask? Buka kunci, lalu lanjutkan pengaturan di NOFX.', 'Already use MetaMask? Unlock it, then continue setup inside NOFX.')}
              </p>
            </a>
            <a
              href="https://app.hyperliquid.xyz/"
              target="_blank"
              rel="noreferrer"
              className="group rounded-xl border border-nofx-gold/20 bg-nofx-gold/10 p-4 transition hover:bg-nofx-gold/15"
            >
              <ExternalLink className="mb-3 h-4 w-4 text-nofx-gold" />
              <div className="font-semibold text-nofx-text">{t3(language, '打开 Hyperliquid', 'Buka Hyperliquid', 'Open Hyperliquid')}</div>
              <p className="mt-2 text-sm leading-6 text-nofx-text-muted">
                {t3(language, '在那里存入 USDC。交易资金保留在你的 Hyperliquid 账户中。', 'Setor USDC di sana. Dana trading tetap di akun Hyperliquid Anda.', 'Deposit USDC there. Trading funds stay in your Hyperliquid account.')}
              </p>
            </a>
          </div>
        </section>

        <section className="grid gap-4 rounded-2xl border border-nofx-gold/20 bg-nofx-bg-lighter p-5 md:grid-cols-[0.72fr_1.28fr] md:p-6">
          <div>
            <div className="text-sm font-semibold uppercase tracking-[0.18em] text-nofx-gold">
              {t3(language, '启动后运行什么', 'Apa yang berjalan setelah peluncuran', 'What runs after launch')}
            </div>
            <p className="mt-3 text-sm leading-6 text-nofx-text-muted">
              {t3(language, '每个周期运行相同的生产环境路径：候选池、行情数据、AI 决策、风控与执行。', 'Jalur produksi yang sama berjalan setiap siklus: universe kandidat, data pasar, keputusan AI, risiko, dan eksekusi.', 'The same production path runs every cycle: candidate universe, market data, AI decision, risk checks and execution.')}
            </p>
          </div>
          <div className="grid gap-3 lg:grid-cols-3">
            {steps.map((item) => (
              <div
                key={item}
                className="flex gap-3 rounded-xl border border-nofx-gold/20 bg-nofx-bg-deeper p-4"
              >
                <CheckCircle2 className="mt-0.5 h-4 w-4 shrink-0 text-nofx-success" />
                <p className="text-sm leading-6 text-nofx-text">{item}</p>
              </div>
            ))}
          </div>
        </section>
      </div>
    </div>
  )
}
