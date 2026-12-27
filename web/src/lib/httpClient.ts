/**
 * 基于 Axios 的 HTTP 客户端
 *
 * Features:
 * - 基于 Axios 的统一请求封装
 * - 自动拦截错误并显示 toast 通知
 * - 网络错误和系统错误会被拦截并通过 toast 展示
 * - 仅业务逻辑错误返回给调用方
 * - 自动处理 401 令牌过期
 */

import axios, { AxiosInstance, AxiosError, AxiosResponse } from 'axios'
import { toast } from 'sonner'
import { t, type Language } from '../i18n/translations'

function getLang(): Language {
  const saved = localStorage.getItem('language')
  return saved === 'zh' || saved === 'id' ? saved : 'en'
}

/** 读取当前界面语言，供 API 层的确认弹窗使用 */
export function currentLanguage(): Language {
  return getLang()
}

/**
 * 业务响应格式 —— 只有业务错误会到达调用方
 */
export interface ConfirmationPreview {
  id: string
  kind: string
  target_kind?: string
  target_id?: string
  summary: string
  risk_notice: string
  expires_at: string
  created_at: string
}

export interface ApiResponse<T = any> {
  success: boolean
  data?: T
  message?: string
  errorKey?: string
  errorParams?: Record<string, string>
  statusCode?: number
  /** 服务器返回的错误类别（如 confirmation_required） */
  code?: string
  /** 409 confirmation_required 时携带的操作预览 */
  confirmation?: ConfirmationPreview
}

export class ApiError extends Error {
  errorKey?: string
  errorParams?: Record<string, string>
  statusCode?: number

  constructor(
    message: string,
    errorKey?: string,
    errorParams?: Record<string, string>,
    statusCode?: number
  ) {
    super(message)
    this.name = 'ApiError'
    this.errorKey = errorKey
    this.errorParams = errorParams
    this.statusCode = statusCode
  }
}

/**
 * HTTP 客户端类
 */
export class HttpClient {
  private axiosInstance: AxiosInstance
  private static isHandling401 = false

  constructor() {
    // 创建 axios 实例
    this.axiosInstance = axios.create({
      baseURL: '/',
      timeout: 30000,
      headers: {
        'Content-Type': 'application/json',
      },
    })

    // 设置拦截器
    this.setupInterceptors()
  }

  /**
   * 重置 401 处理标志（登录成功后调用）
   */
  public reset401Flag(): void {
    HttpClient.isHandling401 = false
  }

  /**
   * 设置请求与响应拦截器
   */
  private setupInterceptors(): void {
    // 请求拦截器 —— 添加认证令牌
    this.axiosInstance.interceptors.request.use(
      (config) => {
        const token = localStorage.getItem('auth_token')
        if (token) {
          config.headers.Authorization = `Bearer ${token}`
        }
        return config
      },
      (error) => {
        return Promise.reject(error)
      }
    )

    // 响应拦截器 —— 处理错误
    this.axiosInstance.interceptors.response.use(
      (response: AxiosResponse) => {
        // 成功响应 —— 直接透传
        return response
      },
      (error: AxiosError) => {
        return this.handleError(error)
      }
    )
  }

  /**
   * 处理不同类型的错误
   * 网络错误和系统错误会被拦截并通过 toast 展示
   * 只有业务错误返回给调用方
   */
  private async handleError(error: AxiosError): Promise<any> {
    const isSilent = (error.config as any)?.silentError === true
    const errorData = error.response?.data as
      | {
          error?: string
          message?: string
          error_key?: string
          error_params?: Record<string, string>
        }
      | undefined
    const serverMessage = errorData?.error || errorData?.message

    // 网络错误（服务器无响应）
    if (!error.response) {
      const isTimeout = error.code === 'ECONNABORTED'
      const lang = getLang()
      const message = isTimeout
        ? t('requestTimedOut', lang)
        : error.message || t('networkError', lang)
      if (!isSilent) {
        toast.error(isTimeout ? t('requestTimedOut', lang) : t('networkError', lang), {
          id: 'network-error',
          description: isTimeout
            ? t('requestTimedOutDesc', lang)
            : t('networkErrorDesc', lang),
        })
      }
      throw new Error(message)
    }

    const status = error.response?.status ?? 0

    // 处理 401 未授权
    if (status === 401) {
      if (HttpClient.isHandling401) {
        throw new Error('Session expired')
      }

      HttpClient.isHandling401 = true

      // 清理
      localStorage.removeItem('auth_token')
      localStorage.removeItem('auth_user')

      // 通知全局监听器
      window.dispatchEvent(new Event('unauthorized'))

      // 仅当前不在登录页时重定向
      if (!window.location.pathname.includes('/login')) {
        const returnUrl = window.location.pathname + window.location.search
        if (returnUrl !== '/login' && returnUrl !== '/') {
          sessionStorage.setItem('returnUrl', returnUrl)
        }

        sessionStorage.setItem('from401', 'true')
        window.location.href = '/login'

        // 返回 pending promise
        return new Promise(() => {})
      }

      throw new Error('Session expired')
    }

    // 处理 403 禁止访问 —— 系统错误
    if (status === 403) {
      if (!isSilent) {
        toast.error('Permission Denied', {
          id: 'permission-denied',
          description: 'You do not have permission to access this resource',
        })
      }
      throw new Error('Permission denied')
    }

    // 处理 404 未找到 —— 系统错误
    if (status === 404) {
      if (!isSilent) {
        toast.error('API Not Found', {
          id: `404-${(error.config as any)?.url || 'unknown'}`,
          description: 'The requested endpoint does not exist (404)',
        })
      }
      throw new Error('API not found')
    }

    // 处理 500+ 服务器错误 —— 系统错误
    if (status >= 500) {
      if (serverMessage) {
        return Promise.reject(error)
      }
      if (!isSilent) {
        toast.error('Server Error', {
          id: 'server-error',
          description: 'Please try again later or contact support',
        })
      }
      throw new Error('Server error')
    }

    // 4xx 错误（除 401/403/404 外）属于业务逻辑错误
    // 返回给调用方处理
    return Promise.reject(error)
  }

  /**
   * 带标准化响应的通用 JSON 请求
   * 系统/网络错误已被拦截并通过 toast 展示
   * 只返回业务错误
   */
  async request<T = any>(
    url: string,
    options: {
      method?: 'GET' | 'POST' | 'PUT' | 'DELETE' | 'PATCH'
      data?: any
      params?: any
      headers?: Record<string, string>
      silent?: boolean
      timeout?: number
    } = {}
  ): Promise<ApiResponse<T>> {
    try {
      const response = await this.axiosInstance.request<T>({
        url,
        method: options.method || 'GET',
        data: options.data,
        params: options.params,
        headers: options.headers,
        timeout: options.timeout,
        ...(options.silent && { silentError: true }),
      })

      // Success
      return {
        success: true,
        data: response.data,
        message: (response.data as any)?.message,
      }
    } catch (error) {
      // 到达这里说明是业务逻辑错误（除 401/403/404 外的 4xx）
      // 系统错误已被拦截并提示
      if (axios.isAxiosError(error) && error.response) {
        const errorData = error.response.data as any
        return {
          success: false,
          message: errorData?.error || errorData?.message || 'Operation failed',
          errorKey: errorData?.error_key,
          errorParams: errorData?.error_params,
          statusCode: error.response.status,
          code: errorData?.code,
          confirmation: errorData?.preview,
        }
      }

      // 网络错误或其他异常（已提示）
      throw error
    }
  }

  /**
   * GET 请求
   */
  async get<T = any>(
    url: string,
    params?: any,
    headers?: Record<string, string>
  ): Promise<ApiResponse<T>> {
    return this.request<T>(url, { method: 'GET', params, headers })
  }

  /**
   * POST 请求
   */
  async post<T = any>(
    url: string,
    data?: any,
    headers?: Record<string, string>
  ): Promise<ApiResponse<T>> {
    return this.request<T>(url, { method: 'POST', data, headers })
  }

  /**
   * PUT 请求
   */
  async put<T = any>(
    url: string,
    data?: any,
    headers?: Record<string, string>
  ): Promise<ApiResponse<T>> {
    return this.request<T>(url, { method: 'PUT', data, headers })
  }

  /**
   * DELETE 请求
   */
  async delete<T = any>(
    url: string,
    headers?: Record<string, string>
  ): Promise<ApiResponse<T>> {
    return this.request<T>(url, { method: 'DELETE', headers })
  }

  /**
   * PATCH 请求
   */
  async patch<T = any>(
    url: string,
    data?: any,
    headers?: Record<string, string>
  ): Promise<ApiResponse<T>> {
    return this.request<T>(url, { method: 'PATCH', data, headers })
  }
}

// Export singleton instance
export const httpClient = new HttpClient()

// Export helper function to reset 401 flag
export const reset401Flag = () => httpClient.reset401Flag()
