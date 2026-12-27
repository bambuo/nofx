import type {
  TraderInfo,
  TraderConfigData,
  CreateTraderRequest,
} from '../../types'
import { API_BASE, httpClient } from './helpers'
import { confirmHeaders, confirmRisk } from './confirmation'
import { ApiError } from '../httpClient'

function throwApiError(
  message: string,
  errorKey?: string,
  errorParams?: Record<string, string>,
  statusCode?: number
): never {
  throw new ApiError(message, errorKey, errorParams, statusCode)
}

export const traderApi = {
  async getTraders(silent?: boolean): Promise<TraderInfo[]> {
    const result = await httpClient.request<TraderInfo[]>(
      `${API_BASE}/my-traders`,
      { silent }
    )
    if (!result.success) throw new Error('Failed to fetch trader list')
    return Array.isArray(result.data) ? result.data : []
  },

  async getPublicTraders(): Promise<any[]> {
    const result = await httpClient.get<any[]>(`${API_BASE}/traders`)
    if (!result.success) throw new Error('Failed to fetch public trader list')
    return result.data!
  },

  async createTrader(request: CreateTraderRequest): Promise<TraderInfo> {
    const result = await httpClient.post<TraderInfo>(
      `${API_BASE}/traders`,
      request
    )
    if (!result.success) {
      throwApiError(
        result.message || 'Failed to create trader',
        result.errorKey,
        result.errorParams,
        result.statusCode
      )
    }
    return result.data!
  },

  async deleteTrader(traderId: string): Promise<void> {
    await confirmRisk((token) =>
      httpClient.delete(`${API_BASE}/traders/${traderId}`, confirmHeaders(token))
    )
  },

  async startTrader(traderId: string): Promise<void> {
    await confirmRisk((token) =>
      httpClient.post(`${API_BASE}/traders/${traderId}/start`, undefined, confirmHeaders(token))
    )
  },

  async stopTrader(traderId: string): Promise<void> {
    await confirmRisk((token) =>
      httpClient.post(`${API_BASE}/traders/${traderId}/stop`, undefined, confirmHeaders(token))
    )
  },

  async toggleCompetition(traderId: string, showInCompetition: boolean): Promise<void> {
    const result = await httpClient.put(
      `${API_BASE}/traders/${traderId}/competition`,
      { show_in_competition: showInCompetition }
    )
    if (!result.success) throw new Error('Failed to update competition visibility')
  },

  async closePosition(traderId: string, symbol: string, side: string): Promise<{ message: string }> {
    return confirmRisk((token) =>
      httpClient.post<{ message: string }>(
        `${API_BASE}/traders/${traderId}/close-position`,
        { symbol, side },
        confirmHeaders(token)
      )
    )
  },

  async updateTraderPrompt(
    traderId: string,
    customPrompt: string
  ): Promise<void> {
    const result = await httpClient.put(
      `${API_BASE}/traders/${traderId}/prompt`,
      { custom_prompt: customPrompt }
    )
    if (!result.success) throw new Error('Failed to update custom prompt')
  },

  async getTraderConfig(
    traderId: string,
    silent?: boolean
  ): Promise<TraderConfigData> {
    const result = await httpClient.request<TraderConfigData>(
      `${API_BASE}/traders/${traderId}/config`,
      { silent }
    )
    if (!result.success) throw new Error('Failed to fetch trader config')
    return result.data!
  },

  async updateTrader(
    traderId: string,
    request: CreateTraderRequest
  ): Promise<TraderInfo> {
    return confirmRisk((token) =>
      httpClient.put<TraderInfo>(
        `${API_BASE}/traders/${traderId}`,
        request,
        confirmHeaders(token)
      )
    )
  },
}
