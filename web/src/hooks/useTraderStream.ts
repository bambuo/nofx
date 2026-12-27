/**
 * useTraderStream —— 订阅后端 /api/ws 实时推送（持仓/订单/决策/净值）。
 *
 * 设计契约：
 * - 连接成功后 SWR 慢轮询兜底（由调用方根据 connected 状态调整 refreshInterval）；
 *   连接失败或服务端未启用时自动退回原有轮询频率，行为不变。
 * - 断线按 1s→2s→5s→10s→30s 退避重连；traderId 或频道变化时重订阅。
 * - 事件只加速能感知，数据一致性以 REST 为准：调用方在 onEvent 里
 *   通过 SWR mutate 写入或触发重验。
 */
import { useEffect, useRef, useState } from 'react'

export type StreamStatus = 'disabled' | 'connecting' | 'open' | 'closed'

interface TraderStreamOptions {
  traderId?: string
  channels: string[]
  /** 收到推送事件；traderId 为事件归属（可能与当前选中交易员不同） */
  onEvent?: (channel: string, data: unknown, traderId: string) => void
  /** 总开关；false 时不建立连接 */
  enabled?: boolean
}

const RECONNECT_DELAYS_MS = [1000, 2000, 5000, 10000, 30000]

function wsURL(): string {
  const protocol = window.location.protocol === 'https:' ? 'wss' : 'ws'
  return `${protocol}://${window.location.host}/api/ws`
}

export function useTraderStream(options: TraderStreamOptions): StreamStatus {
  const { traderId, channels, onEvent, enabled = true } = options
  const [status, setStatus] = useState<StreamStatus>('disabled')

  // 用 ref 持有最新回调，避免回调变化导致连接反复重建。
  const onEventRef = useRef(onEvent)
  onEventRef.current = onEvent
  const channelsKey = channels.join(',')

  useEffect(() => {
    if (!enabled || !traderId || channels.length === 0) {
      setStatus('disabled')
      return
    }
    const token = localStorage.getItem('auth_token')
    if (!token) {
      setStatus('disabled')
      return
    }

    let ws: WebSocket | null = null
    let reconnectTimer: ReturnType<typeof setTimeout> | null = null
    let attempts = 0
    let disposed = false
    let currentTraderId = traderId

    const connect = () => {
      if (disposed) return
      setStatus('connecting')
      const socket = new WebSocket(wsURL())
      ws = socket

      socket.onopen = () => {
        if (socket !== ws || disposed) return
        socket.send(
          JSON.stringify({ type: 'auth', token })
        )
      }

      socket.onmessage = (ev) => {
        if (socket !== ws) return
        let frame: { type?: string; trader_id?: string; channel?: string; data?: unknown }
        try {
          frame = JSON.parse(ev.data as string)
        } catch {
          return
        }
        switch (frame.type) {
          case 'auth_ok':
            attempts = 0
            setStatus('open')
            socket.send(
              JSON.stringify({
                type: 'subscribe',
                trader_id: currentTraderId,
                channels: channels,
              })
            )
            break
          case 'event':
            if (frame.channel) {
              onEventRef.current?.(frame.channel, frame.data, frame.trader_id || '')
            }
            break
          case 'error':
            // 订阅被拒视为推送降级，调用方回退原有轮询频率。
            console.warn('[实时推送] 服务端拒绝：', frame)
            setStatus('closed')
            break
          default:
            break
        }
      }

      socket.onclose = () => {
        if (socket !== ws || disposed) return
        ws = null
        setStatus('closed')
        const delay = RECONNECT_DELAYS_MS[Math.min(attempts, RECONNECT_DELAYS_MS.length - 1)]
        attempts++
        reconnectTimer = setTimeout(connect, delay)
      }

      socket.onerror = () => {
        // onclose 会紧随其后，重连逻辑在 onclose 里处理。
      }
    }

    connect()

    return () => {
      disposed = true
      if (reconnectTimer) {
        clearTimeout(reconnectTimer)
      }
      if (ws) {
        // 置空引用后再关闭，避免 onclose 触发重连。
        const socket = ws
        ws = null
        socket.onclose = null
        socket.close()
      }
      setStatus('disabled')
    }
    // channelsKey 参与依赖：频道集合变化时重订阅。
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [enabled, traderId, channelsKey])

  return status
}
