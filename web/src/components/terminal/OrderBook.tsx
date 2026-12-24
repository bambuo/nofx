import { useEffect, useMemo, useRef, useState } from 'react'

function td(lang: string, zh: string, id: string, en: string) {
  return lang === 'zh' ? zh : lang === 'id' ? id : en
}

/**
 * OrderBook 为单个交易标的渲染实时 L2 深度阶梯，数据直接来自
 * Hyperliquid 公开 WebSocket（`l2Book`）。应用交易的是
 * 名为 "xyz" 的 Hyperliquid 构建者部署永续 DEX，用于合成/股票
 * 市场（xyz:SP500、xyz:SKHX 等），主流加密货币则使用主 DEX
 * （BTC、ETH 等）。我们通过 xyz dex 的 `allMids` 币种集合解析
 * symbol 属于哪个 DEX，然后订阅对应的 `l2Book` 数据流。
 *
 * 仅使用真实数据 —— 不使用合成深度。
 */

const HL_INFO = 'https://api.hyperliquid.xyz/info'
const HL_WS = 'wss://api.hyperliquid.xyz/ws'
const DEPTH = 11 // 每侧档位数

interface Level {
  px: number
  sz: number
}
interface BookState {
  coin: string
  bids: Level[]
  asks: Level[]
}

function baseSymbol(raw: string): string {
  return raw
    .toUpperCase()
    .replace(/^XYZ:/, '')
    .replace(/(USDT|USDC|USD)$/, '')
}

// 将基础 symbol 解析为 Hyperliquid coin id。xyz dex 成员带
// "xyz:" 前缀；其他均视为主 DEX 币种。
function resolveCoin(base: string, xyzSet: Set<string>): string {
  if (!base) return ''
  return xyzSet.has(base) ? `xyz:${base}` : base
}

function fmtPx(px: number): string {
  if (px >= 1000) return px.toLocaleString('en-US', { maximumFractionDigits: 1 })
  if (px >= 1) return px.toLocaleString('en-US', { maximumFractionDigits: 3 })
  return px.toLocaleString('en-US', { maximumFractionDigits: 5 })
}
function fmtSz(sz: number): string {
  if (sz >= 1000) return `${(sz / 1000).toFixed(1)}k`
  if (sz >= 1) return sz.toFixed(2)
  return sz.toFixed(3)
}

interface OrderBookProps {
  /* * 原始业务 symbol（例如仓位 symbol 或候选币种） */
  symbol: string
  /* * 可选入场价，用于在深度阶梯上标出用户持仓价位 */
  markPrice?: number
  language?: string
}

export function OrderBook({ symbol, markPrice, language = 'en' }: OrderBookProps) {
  const base = useMemo(() => baseSymbol(symbol || ''), [symbol])
  const [xyzSet, setXyzSet] = useState<Set<string>>(new Set())
  const [book, setBook] = useState<BookState | null>(null)
  const [status, setStatus] = useState<'connecting' | 'live' | 'down'>('connecting')

  // 一次性：获取 xyz dex 币种集合以便解析 symbol
  useEffect(() => {
    let alive = true
    fetch(HL_INFO, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ type: 'allMids', dex: 'xyz' }),
    })
      .then((r) => r.json())
      .then((mids: Record<string, string>) => {
        if (!alive) return
        const set = new Set<string>()
        for (const k of Object.keys(mids || {})) set.add(k.replace(/^xyz:/, '').toUpperCase())
        setXyzSet(set)
      })
      .catch(() => {
        /* CORS/离线 —— 回退到主 DEX 解析（空集合） */
      })
    return () => {
      alive = false
    }
  }, [])

  const coin = useMemo(() => resolveCoin(base, xyzSet), [base, xyzSet])

  // 实时 L2 数据流
  const pending = useRef<BookState | null>(null)
  useEffect(() => {
    if (!coin) return
    let ws: WebSocket | null = null
    let raf: number | null = null
    let retry: ReturnType<typeof setTimeout> | null = null
    let closed = false

    const connect = () => {
      setStatus('connecting')
      ws = new WebSocket(HL_WS)
      ws.onopen = () => {
        ws?.send(JSON.stringify({ method: 'subscribe', subscription: { type: 'l2Book', coin } }))
      }
      ws.onmessage = (ev) => {
        try {
          const msg = JSON.parse(ev.data)
          if (msg.channel !== 'l2Book' || !msg.data) return
          const lv = msg.data.levels
          if (!Array.isArray(lv) || lv.length < 2) return
          const toLevels = (arr: { px: string; sz: string }[]): Level[] =>
            arr.slice(0, DEPTH).map((l) => ({ px: parseFloat(l.px), sz: parseFloat(l.sz) }))
          pending.current = { coin: msg.data.coin, bids: toLevels(lv[0]), asks: toLevels(lv[1]) }
          setStatus('live')
        } catch {
          /* 忽略格式错误的帧 */
        }
      }
      ws.onclose = () => {
        if (closed) return
        setStatus('down')
        retry = setTimeout(connect, 1500)
      }
      ws.onerror = () => ws?.close()
    }

    connect()
    // 每个动画帧（约 16ms）刷新，使单行在交易所推送变化的瞬间
    // 更新 —— 毫秒级，而非批量间隔
    const loop = () => {
      if (pending.current) {
        setBook(pending.current)
        pending.current = null
      }
      raf = requestAnimationFrame(loop)
    }
    raf = requestAnimationFrame(loop)

    return () => {
      closed = true
      if (raf) cancelAnimationFrame(raf)
      if (retry) clearTimeout(retry)
      try {
        ws?.send(JSON.stringify({ method: 'unsubscribe', subscription: { type: 'l2Book', coin } }))
      } catch {
        /* socket 已关闭 */
      }
      ws?.close()
    }
  }, [coin])

  const view = useMemo(() => {
    if (!book) return null
    const asks = book.asks.slice(0, DEPTH)
    const bids = book.bids.slice(0, DEPTH)
    // 用于背景条的累计深度
    let ca = 0
    const askRows = asks.map((l) => ({ ...l, cum: (ca += l.sz) }))
    let cb = 0
    const bidRows = bids.map((l) => ({ ...l, cum: (cb += l.sz) }))
    const maxCum = Math.max(ca, cb, 1)
    const bestAsk = asks[0]?.px ?? 0
    const bestBid = bids[0]?.px ?? 0
    const mid = bestAsk && bestBid ? (bestAsk + bestBid) / 2 : 0
    const spread = bestAsk && bestBid ? bestAsk - bestBid : 0
    const spreadBps = mid ? (spread / mid) * 10000 : 0
    // 可见订单簿的买卖压力（按名义价值）
    const bidVol = bidRows.reduce((s, l) => s + l.sz * l.px, 0)
    const askVol = askRows.reduce((s, l) => s + l.sz * l.px, 0)
    const bidPct = bidVol + askVol > 0 ? (bidVol / (bidVol + askVol)) * 100 : 50
    // 最接近用户入场价的可见档位 —— 用 ▸ 标记
    let markLevel: number | undefined
    if (markPrice) {
      let bd = Infinity
      for (const l of [...asks, ...bids]) {
        const d = Math.abs(l.px - markPrice)
        if (d < bd) {
          bd = d
          markLevel = l.px
        }
      }
    }
    return { askRows: askRows.reverse(), bidRows, maxCum, mid, spread, spreadBps, bidPct, markLevel }
  }, [book, markPrice])

  const rowH = 16

  return (
    <div style={{ fontFamily: 'var(--tm-mono)' }}>
      <div style={{ display: 'flex', alignItems: 'baseline', gap: 8, marginBottom: 6 }}>
        <span className="tm-px" style={{ fontSize: 11 }}>{td(language, '订单簿', 'Buku Pesanan', 'Order book')}</span>
        <span className="tm-sc">L2 · {coin || base || '—'}</span>
        <span
          className="tm-sc"
          style={{ marginLeft: 'auto', color: status === 'live' ? 'var(--tm-up)' : 'var(--tm-muted)' }}
        >
          {status === 'live' ? td(language, '● 实时', '● langsung', '● live') : status === 'connecting' ? td(language, '○ 同步', '○ sinkron', '○ sync') : td(language, '○ 断开', '○ turun', '○ down')}
        </span>
      </div>

      {!view ? (
        <div className="tm-sc" style={{ padding: '16px 0' }}>{td(language, '正在连接 Hyperliquid…', 'Menghubungkan ke Hyperliquid…', 'Connecting to Hyperliquid…')}</div>
      ) : (
        <div style={{ fontSize: 11 }}>
          {/* 列标题 */}
          <div className="tm-sc" style={{ display: 'grid', gridTemplateColumns: '1fr 1fr 1fr', gap: 4, marginBottom: 2 }}>
            <span>{td(language, '价格', 'harga', 'price')}</span>
            <span style={{ textAlign: 'right' }}>{td(language, '数量', 'ukuran', 'size')}</span>
            <span style={{ textAlign: 'right' }}>{td(language, '累计 $', 'kum $', 'cum $')}</span>
          </div>

          {/* 卖盘（红色），最优卖价最接近中间价 —— 以 PRICE 为键，使每个档位
              保持自身标识，数量变化时独立闪烁 */}
          {view.askRows.map((l) => (
            <Row key={`a-${l.px}`} px={l.px} sz={l.sz} cum={l.cum} maxCum={view.maxCum} side="ask" h={rowH} mark={view.markLevel} />
          ))}

          {/* 中间价 / 价差 */}
          <div
            className="tm-mono"
            style={{
              display: 'flex',
              alignItems: 'center',
              gap: 8,
              padding: '3px 0',
              margin: '2px 0',
              borderTop: '1px solid var(--tm-hair)',
              borderBottom: '1px solid var(--tm-hair)',
            }}
          >
            <span className="tm-px" style={{ fontSize: 12, color: 'var(--tm-red)' }}>{fmtPx(view.mid)}</span>
            <span className="tm-sc" style={{ marginLeft: 'auto' }}>{td(language, '价差', 'selisih', 'spread')} {fmtPx(view.spread)} · {view.spreadBps.toFixed(1)}bps</span>
          </div>

          {/* 买盘（绿色）—— 以价格为键，同样独立闪烁 */}
          {view.bidRows.map((l) => (
            <Row key={`b-${l.px}`} px={l.px} sz={l.sz} cum={l.cum} maxCum={view.maxCum} side="bid" h={rowH} mark={view.markLevel} />
          ))}

          {/* 可见订单簿的买卖压力 */}
          <div style={{ marginTop: 7 }}>
            <div style={{ display: 'flex', height: 6 }}>
              <div style={{ width: `${view.bidPct}%`, background: 'var(--tm-up)', transition: 'width 0.2s ease-out' }} />
              <div style={{ flex: 1, background: 'var(--tm-dn)' }} />
            </div>
            <div className="tm-sc" style={{ display: 'flex', fontSize: 9, marginTop: 2 }}>
              <span className="tm-up">{td(language, '买', 'B', 'B')} {view.bidPct.toFixed(1)}%</span>
              <span style={{ marginLeft: 'auto' }} className="tm-dn">{(100 - view.bidPct).toFixed(1)}% {td(language, '卖', 'S', 'S')}</span>
            </div>
          </div>
        </div>
      )}
    </div>
  )
}

interface RowProps {
  px: number
  sz: number
  cum: number
  maxCum: number
  side: 'ask' | 'bid'
  h: number
  mark?: number
}
function fmtNotional(n: number): string {
  if (n >= 1e9) return `$${(n / 1e9).toFixed(2)}B`
  if (n >= 1e6) return `$${(n / 1e6).toFixed(2)}M`
  if (n >= 1e3) return `$${(n / 1e3).toFixed(1)}K`
  return `$${n.toFixed(0)}`
}
function Row({ px, sz, cum, maxCum, side, h, mark }: RowProps) {
  const pct = Math.min(100, (cum / maxCum) * 100)
  const color = side === 'ask' ? 'var(--tm-dn)' : 'var(--tm-up)'
  // 加粗的累计深度条，靠近边缘更饱和，并随订单簿更新
  // 动画调整宽度（实时“增长阶梯”效果）
  const bar = side === 'ask'
    ? 'linear-gradient(to left, rgba(214,67,58,0.36), rgba(214,67,58,0.05))'
    : 'linear-gradient(to left, rgba(46,139,87,0.36), rgba(46,139,87,0.05))'
  const isMark = mark != null && px === mark

  // 此 Row 实例以价格为键，因此这些 ref 跨更新保留 ——
  // 仅当该档位数量实际变化时闪烁绿色/红色，并保持
  // 方向类名直到下次变化才更新，避免动画被 60fps 重渲染
  // 截断。
  const prevSz = useRef(sz)
  const dirRef = useRef('')
  if (sz !== prevSz.current) {
    dirRef.current = sz > prevSz.current ? 'ob-up' : 'ob-dn'
    prevSz.current = sz
  }

  return (
    <div style={{ position: 'relative', height: h, display: 'flex', alignItems: 'center' }}>
      {/* 逐行闪烁覆盖层 —— 以数量为键，使它在当前档位数量变化时
          恰好重新挂载（重播动画） */}
      <div key={sz} className={dirRef.current} style={{ position: 'absolute', inset: 0, pointerEvents: 'none' }} />
      <div style={{ position: 'absolute', right: 0, top: 0, bottom: 0, width: `${pct}%`, background: bar, transition: 'width 0.16s ease-out' }} />
      <div style={{ position: 'relative', display: 'grid', gridTemplateColumns: '1fr 1fr 1fr', gap: 4, width: '100%', alignItems: 'center' }}>
        <span style={{ color, fontWeight: isMark ? 700 : 500 }}>
          {isMark ? '▸ ' : ''}{fmtPx(px)}
        </span>
        <span style={{ textAlign: 'right', color: 'var(--tm-ink)' }}>{fmtSz(sz)}</span>
        <span style={{ textAlign: 'right', color: 'var(--tm-muted)' }}>{fmtNotional(cum * px)}</span>
      </div>
    </div>
  )
}

export default OrderBook
