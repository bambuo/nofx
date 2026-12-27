import { act, renderHook } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { useTraderStream } from './useTraderStream'

// 最小 WebSocket 桩：记录发送帧，允许测试模拟服务端推送。
class MockWebSocket {
  static instances: MockWebSocket[] = []
  static OPEN = 1
  static CONNECTING = 0
  static CLOSED = 3
  url: string
  readyState = MockWebSocket.CONNECTING
  onopen: (() => void) | null = null
  onmessage: ((ev: { data: string }) => void) | null = null
  onclose: (() => void) | null = null
  onerror: (() => void) | null = null
  sent: string[] = []

  constructor(url: string) {
    this.url = url
    MockWebSocket.instances.push(this)
  }

  send(data: string) {
    this.sent.push(data)
  }

  close() {
    this.readyState = MockWebSocket.CLOSED
    this.onclose?.()
  }

  // 模拟服务端：握手成功并发送一帧。
  serverOpen(frame?: Record<string, unknown>) {
    this.readyState = MockWebSocket.OPEN
    this.onopen?.()
    if (frame) this.serverFrame(frame)
  }

  serverFrame(frame: Record<string, unknown>) {
    this.onmessage?.({ data: JSON.stringify(frame) })
  }
}

function lastSocket(): MockWebSocket {
  const instances = MockWebSocket.instances
  return instances[instances.length - 1]
}

describe('useTraderStream', () => {
  beforeEach(() => {
    MockWebSocket.instances = []
    vi.stubGlobal('WebSocket', MockWebSocket as unknown as typeof WebSocket)
    localStorage.setItem('auth_token', 'test-token')
    vi.useFakeTimers()
  })

  afterEach(() => {
    vi.useRealTimers()
    vi.unstubAllGlobals()
    localStorage.removeItem('auth_token')
  })

  it('认证成功后按频道订阅并把事件分发给 onEvent', () => {
    const onEvent = vi.fn()
    const { result } = renderHook(() =>
      useTraderStream({
        traderId: 'tr-1',
        channels: ['positions', 'equity'],
        onEvent,
      })
    )

    const socket = lastSocket()
    act(() => socket.serverOpen({ type: 'auth_ok' }))
    expect(result.current).toBe('open')

    // 第一帧 auth，第二帧 subscribe。
    const authFrame = JSON.parse(socket.sent[0])
    expect(authFrame).toMatchObject({ type: 'auth', token: 'test-token' })
    const subFrame = JSON.parse(socket.sent[1])
    expect(subFrame).toMatchObject({
      type: 'subscribe',
      trader_id: 'tr-1',
      channels: ['positions', 'equity'],
    })

    act(() =>
      socket.serverFrame({
        type: 'event',
        channel: 'positions',
        trader_id: 'tr-1',
        data: { trader_id: 'tr-1', symbols: ['BTCUSDT'] },
      })
    )
    expect(onEvent).toHaveBeenCalledWith('positions', { trader_id: 'tr-1', symbols: ['BTCUSDT'] }, 'tr-1')
  })

  it('断线后按退避重连并重新认证订阅', () => {
    renderHook(() =>
      useTraderStream({ traderId: 'tr-1', channels: ['positions'] })
    )
    const first = lastSocket()
    act(() => first.serverOpen({ type: 'auth_ok' }))

    act(() => first.close())
    expect(lastSocket()).toBe(first) // 尚未重连

    act(() => vi.advanceTimersByTime(1000)) // 第一档退避 1s
    const second = lastSocket()
    expect(second).not.toBe(first)
    act(() => second.serverOpen({ type: 'auth_ok' }))
    // 重连后重新发送认证帧。
    expect(JSON.parse(second.sent[0]).type).toBe('auth')
  })

  it('认证成功前断开时退避递增，不会重置为 1s', () => {
    renderHook(() =>
      useTraderStream({ traderId: 'tr-1', channels: ['positions'] })
    )
    const first = lastSocket()
    act(() => first.serverOpen()) // 握手成功但未收到 auth_ok
    act(() => first.close())

    act(() => vi.advanceTimersByTime(1000))
    const second = lastSocket()
    expect(second).not.toBe(first)
    act(() => second.serverOpen())
    act(() => second.close())

    act(() => vi.advanceTimersByTime(1999))
    expect(lastSocket()).toBe(second) // 第二档退避 2s 未到，不应重连
    act(() => vi.advanceTimersByTime(1))
    expect(lastSocket()).not.toBe(second)
  })

  it('收到服务端 error 帧时状态降级为 closed', () => {
    const { result } = renderHook(() =>
      useTraderStream({ traderId: 'tr-1', channels: ['positions'] })
    )
    const socket = lastSocket()
    act(() => socket.serverOpen({ type: 'auth_ok' }))
    expect(result.current).toBe('open')

    act(() => socket.serverFrame({ type: 'error', error: 'trader not found' }))
    expect(result.current).toBe('closed')
  })

  it('disabled 或未登录时不建立连接', () => {
    const { result, rerender } = renderHook(() =>
      useTraderStream({ traderId: 'tr-1', channels: ['positions'], enabled: false })
    )
    expect(result.current).toBe('disabled')
    expect(MockWebSocket.instances).toHaveLength(0)

    localStorage.removeItem('auth_token')
    rerender()
    act(() => vi.advanceTimersByTime(100))
    expect(MockWebSocket.instances).toHaveLength(0)
  })

  it('traderId 变化时关闭旧连接并按新交易员重订阅', () => {
    const { rerender } = renderHook(
      ({ traderId }) =>
        useTraderStream({ traderId, channels: ['positions'] }),
      { initialProps: { traderId: 'tr-1' } }
    )
    const first = lastSocket()
    act(() => first.serverOpen({ type: 'auth_ok' }))

    rerender({ traderId: 'tr-2' })
    expect(first.onclose).toBeNull() // 旧连接被静默关闭，不触发重连
    const second = lastSocket()
    expect(second).not.toBe(first)
    act(() => second.serverOpen({ type: 'auth_ok' }))
    const subFrame = JSON.parse(second.sent[1])
    expect(subFrame.trader_id).toBe('tr-2')
  })
})
