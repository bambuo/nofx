import { API_BASE, httpClient } from './helpers'

export interface AssistantModelOption {
  id: string
  name: string
  provider: string
  model?: string
}

export interface AssistantConfig {
  enabled: boolean
  runtime: string
  models: AssistantModelOption[]
  default_model_id?: string
}

export interface AssistantSession {
  id: string
  title: string
  message_count: number
  updated_at: string
}

export interface AssistantMessage {
  role: 'user' | 'assistant'
  content: string
  timestamp?: string
}

export interface AssistantAction {
  id: string
  session_id: string
  kind: string
  trader_id: string
  trader_name: string
  summary: string
  risk_notice: string
  status: string
  expires_at: string
  created_at: string
  completed_at?: string
  error?: string
}

export interface AssistantChatResult {
  session_id: string
  reply: string
  tool_calls?: string[]
  pending_actions?: AssistantAction[]
}

function ensureSuccess<T>(result: {
  success: boolean
  data?: T
  message?: string
}): T {
  if (!result.success || result.data === undefined) {
    throw new Error(result.message || 'Assistant request failed')
  }
  return result.data
}

export const assistantApi = {
  async getConfig(): Promise<AssistantConfig> {
    return ensureSuccess(
      await httpClient.get<AssistantConfig>(`${API_BASE}/assistant/config`)
    )
  },

  async listSessions(): Promise<AssistantSession[]> {
    const data = ensureSuccess(
      await httpClient.get<AssistantSession[]>(`${API_BASE}/assistant/sessions`)
    )
    return Array.isArray(data) ? data : []
  },

  async getMessages(sessionId: string): Promise<AssistantMessage[]> {
    const data = ensureSuccess(
      await httpClient.get<AssistantMessage[]>(
        `${API_BASE}/assistant/sessions/${encodeURIComponent(sessionId)}`
      )
    )
    return Array.isArray(data) ? data : []
  },

  async getActions(sessionId: string): Promise<AssistantAction[]> {
    const data = ensureSuccess(
      await httpClient.get<AssistantAction[]>(
        `${API_BASE}/assistant/sessions/${encodeURIComponent(sessionId)}/actions`
      )
    )
    return Array.isArray(data) ? data : []
  },

  async deleteSession(sessionId: string): Promise<void> {
    ensureSuccess(
      await httpClient.delete<{ message: string }>(
        `${API_BASE}/assistant/sessions/${encodeURIComponent(sessionId)}`
      )
    )
  },

  async chat(request: {
    session_id?: string
    model_id?: string
    message: string
  }): Promise<AssistantChatResult> {
    const result = await httpClient.request<AssistantChatResult>(
      `${API_BASE}/assistant/chat`,
      { method: 'POST', data: request, timeout: 150000 }
    )
    return ensureSuccess(result)
  },

  async confirmAction(actionId: string): Promise<AssistantAction> {
    return ensureSuccess(
      await httpClient.post<AssistantAction>(
        `${API_BASE}/assistant/actions/${encodeURIComponent(actionId)}/confirm`
      )
    )
  },

  async cancelAction(actionId: string): Promise<AssistantAction> {
    return ensureSuccess(
      await httpClient.post<AssistantAction>(
        `${API_BASE}/assistant/actions/${encodeURIComponent(actionId)}/cancel`
      )
    )
  },
}
