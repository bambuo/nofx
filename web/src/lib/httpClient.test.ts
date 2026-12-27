import { beforeEach, afterEach, describe, expect, it, vi } from 'vitest'
import { AxiosError, type AxiosAdapter, type AxiosResponse, type InternalAxiosRequestConfig } from 'axios'
import { HttpClient, reset401Flag } from './httpClient'

vi.mock('sonner', () => ({
  toast: { error: vi.fn() },
}))

import { toast } from 'sonner'

function setAdapter(client: HttpClient, adapter: AxiosAdapter) {
  // axiosInstance 是私有字段；测试注入自定义 adapter 以避免真实网络请求。
  ;(client as unknown as { axiosInstance: { defaults: { adapter: AxiosAdapter } } }).axiosInstance.defaults.adapter = adapter
}

function okResponse(config: InternalAxiosRequestConfig, data: unknown): AxiosResponse {
  return { data, status: 200, statusText: 'OK', headers: {}, config }
}

function failResponse(
  config: InternalAxiosRequestConfig,
  status: number,
  data: unknown
): AxiosError {
  const response: AxiosResponse = { data, status, statusText: 'Error', headers: {}, config }
  return new AxiosError(`Request failed with status code ${status}`, 'ERR_BAD_REQUEST', config, {}, response)
}

function headerOf(config: InternalAxiosRequestConfig, name: string): string | undefined {
  const headers = config.headers as { get?: (key: string) => unknown } & Record<string, unknown>
  if (typeof headers?.get === 'function') {
    const value = headers.get(name)
    return typeof value === 'string' ? value : undefined
  }
  return typeof headers?.[name] === 'string' ? (headers[name] as string) : undefined
}

describe('httpClient', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    reset401Flag()
    sessionStorage.clear()
    window.history.pushState({}, '', '/')
    localStorage.clear()
  })

  afterEach(() => {
    reset401Flag()
    sessionStorage.clear()
    window.history.pushState({}, '', '/')
  })

  it('请求拦截器从 localStorage 读取令牌并附带 Authorization 头', async () => {
    localStorage.setItem('auth_token', 'tok-123')
    const client = new HttpClient()
    let seenAuth: string | undefined = 'unset'
    setAdapter(client, async (config) => {
      seenAuth = headerOf(config, 'Authorization')
      return okResponse(config, { value: 42, message: 'done' })
    })

    const res = await client.get<{ value: number; message: string }>('/api/x')
    expect(seenAuth).toBe('Bearer tok-123')
    expect(res.success).toBe(true)
    expect(res.data).toEqual({ value: 42, message: 'done' })
    expect(res.message).toBe('done')
    expect(toast.error).not.toHaveBeenCalled()
  })

  it('未登录时不附带 Authorization 头', async () => {
    const client = new HttpClient()
    let seenAuth: string | undefined = 'unset'
    setAdapter(client, async (config) => {
      seenAuth = headerOf(config, 'Authorization')
      return okResponse(config, {})
    })

    await client.get('/api/x')
    expect(seenAuth).toBeUndefined()
  })

  it('409 confirmation_required 作为业务失败返回，并透传确认预览', async () => {
    const client = new HttpClient()
    const preview = {
      id: 'preview-1',
      kind: 'delete_trader',
      summary: '删除交易员',
      risk_notice: '不可恢复',
      expires_at: '2026-01-01T00:00:00Z',
      created_at: '2025-12-31T00:00:00Z',
    }
    setAdapter(client, async (config) => {
      throw failResponse(config, 409, {
        error: 'Confirmation required',
        error_key: 'confirmationRequired',
        error_params: { action: 'delete' },
        code: 'confirmation_required',
        preview,
      })
    })

    const res = await client.post('/api/traders/x', {})
    expect(res.success).toBe(false)
    expect(res.message).toBe('Confirmation required')
    expect(res.errorKey).toBe('confirmationRequired')
    expect(res.errorParams).toEqual({ action: 'delete' })
    expect(res.statusCode).toBe(409)
    expect(res.code).toBe('confirmation_required')
    expect(res.confirmation).toEqual(preview)
    expect(toast.error).not.toHaveBeenCalled()
  })

  it('登录页收到 401：清理本地令牌、广播 unauthorized 并拒绝', async () => {
    localStorage.setItem('auth_token', 'tok-123')
    localStorage.setItem('auth_user', '{"id":"u1"}')
    window.history.pushState({}, '', '/login')
    const events: Event[] = []
    const listener = (e: Event) => events.push(e)
    window.addEventListener('unauthorized', listener)

    const client = new HttpClient()
    setAdapter(client, async (config) => {
      throw failResponse(config, 401, { error: 'Unauthorized' })
    })

    await expect(client.get('/api/private')).rejects.toThrow('Session expired')
    expect(localStorage.getItem('auth_token')).toBeNull()
    expect(localStorage.getItem('auth_user')).toBeNull()
    expect(events).toHaveLength(1)
    expect(sessionStorage.getItem('from401')).toBeNull()
    window.removeEventListener('unauthorized', listener)
  })

  it('非登录页收到 401：记录 returnUrl/from401，且重复 401 不重复处理', async () => {
    localStorage.setItem('auth_token', 'tok-123')
    localStorage.setItem('auth_user', '{"id":"u1"}')
    window.history.pushState({}, '', '/dashboard?trader=abc')
    const events: Event[] = []
    const listener = (e: Event) => events.push(e)
    window.addEventListener('unauthorized', listener)

    const client = new HttpClient()
    setAdapter(client, async (config) => {
      throw failResponse(config, 401, { error: 'Unauthorized' })
    })

    // 首次 401 会重定向（返回永不 settle 的 promise），不 await
    void client.get('/api/private')
    await vi.waitFor(() => {
      expect(sessionStorage.getItem('from401')).toBe('true')
    })
    expect(localStorage.getItem('auth_token')).toBeNull()
    expect(sessionStorage.getItem('returnUrl')).toBe('/dashboard?trader=abc')
    expect(events).toHaveLength(1)

    // 标记已置位：后续 401 直接拒绝且不重复广播
    await expect(client.get('/api/private')).rejects.toThrow('Session expired')
    expect(events).toHaveLength(1)
    window.removeEventListener('unauthorized', listener)
  })

  it('403/404 走系统错误提示并拒绝', async () => {
    const client = new HttpClient()
    setAdapter(client, async (config) => {
      throw failResponse(config, 403, { error: 'Forbidden' })
    })
    await expect(client.get('/api/x')).rejects.toThrow('Permission denied')
    expect(toast.error).toHaveBeenCalled()

    vi.clearAllMocks()
    setAdapter(client, async (config) => {
      throw failResponse(config, 404, { error: 'Not found' })
    })
    await expect(client.get('/api/x')).rejects.toThrow('API not found')
    expect(toast.error).toHaveBeenCalled()
  })

  it('500 有服务端消息时返回业务失败对象，无消息时提示并拒绝', async () => {
    const client = new HttpClient()
    setAdapter(client, async (config) => {
      throw failResponse(config, 500, { error: 'database is down' })
    })
    const res = await client.get('/api/x')
    expect(res.success).toBe(false)
    expect(res.message).toBe('database is down')
    expect(res.statusCode).toBe(500)

    vi.clearAllMocks()
    setAdapter(client, async (config) => {
      throw failResponse(config, 500, {})
    })
    await expect(client.get('/api/x')).rejects.toThrow('Server error')
    expect(toast.error).toHaveBeenCalled()
  })

  it('网络超时与网络错误：默认提示，silent 模式不提示', async () => {
    const client = new HttpClient()
    setAdapter(client, async (config) => {
      throw new AxiosError('timeout of 30000ms exceeded', 'ECONNABORTED', config)
    })
    await expect(client.get('/api/x')).rejects.toThrow('Request timed out')
    expect(toast.error).toHaveBeenCalledTimes(1)

    vi.clearAllMocks()
    await expect(client.request('/api/x', { silent: true })).rejects.toThrow('Request timed out')
    expect(toast.error).not.toHaveBeenCalled()

    vi.clearAllMocks()
    setAdapter(client, async (config) => {
      throw new AxiosError('Network Error', 'ERR_NETWORK', config)
    })
    await expect(client.get('/api/x')).rejects.toThrow('Network Error')
    expect(toast.error).toHaveBeenCalledTimes(1)
  })
})
