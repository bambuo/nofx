import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type KeyboardEvent,
} from 'react'
import {
  AlertTriangle,
  Bot,
  Check,
  ChevronDown,
  Clock3,
  Loader2,
  MessageSquarePlus,
  Send,
  ShieldCheck,
  Trash2,
  X,
} from 'lucide-react'
import { useLanguage } from '../contexts/LanguageContext'
import {
  assistantApi,
  type AssistantAction,
  type AssistantConfig,
  type AssistantMessage,
  type AssistantSession,
} from '../lib/api/assistant'

const copy = {
  en: {
    title: 'NOFXi Assistant',
    subtitle: 'Inspect your traders and act with confirmation',
    newChat: 'New conversation',
    conversations: 'Conversations',
    model: 'Model',
    emptyTitle: 'How can I help with your trading setup?',
    emptyBody:
      'Ask about configured traders, running state, balances or open positions. Stopping a live trader always requires a separate confirmation.',
    suggestion1: 'Which of my traders are running?',
    suggestion2: 'Show my trader positions and account summary',
    suggestion3: 'Review the configuration of my active traders',
    placeholder: 'Ask NOFXi…',
    send: 'Send',
    thinking: 'Reading your account state…',
    noModelTitle: 'Connect an AI model first',
    noModelBody:
      'Add and enable an OpenAI-compatible, Gemini or Claude model in Settings. Its credentials stay on the server.',
    openSettings: 'Open model settings',
    confirm: 'Confirm stop',
    cancel: 'Cancel',
    pending: 'Awaiting confirmation',
    completed: 'Completed',
    canceled: 'Canceled',
    expired: 'Expired',
    failed: 'Failed',
    expires: 'Expires',
    deleteTitle: 'Delete conversation',
    confirmedNotice: 'Trader stop confirmed and executed.',
    canceledNotice: 'Action canceled. Nothing was executed.',
    loadError: 'Unable to load the assistant.',
    back: 'Conversations',
  },
  zh: {
    title: 'NOFXi 助手',
    subtitle: '查询交易状态，重要操作由你确认后执行',
    newChat: '新对话',
    conversations: '历史对话',
    model: '模型',
    emptyTitle: '今天想了解哪项交易状态？',
    emptyBody:
      '可以询问已配置的 trader、运行状态、账户余额或持仓。停止实盘 trader 会先生成预览，并由你单独确认。',
    suggestion1: '哪些 trader 正在运行？',
    suggestion2: '查看运行中 trader 的持仓和账户摘要',
    suggestion3: '检查当前运行 trader 的配置',
    placeholder: '向 NOFXi 提问…',
    send: '发送',
    thinking: '正在读取账户状态…',
    noModelTitle: '请先连接 AI 模型',
    noModelBody:
      '请在设置中添加并启用 OpenAI 兼容、Gemini 或 Claude 模型。密钥只保存在服务端。',
    openSettings: '打开模型设置',
    confirm: '确认停止',
    cancel: '取消',
    pending: '等待确认',
    completed: '已完成',
    canceled: '已取消',
    expired: '已过期',
    failed: '执行失败',
    expires: '有效期至',
    deleteTitle: '删除对话',
    confirmedNotice: '已确认并执行停止 trader。',
    canceledNotice: '已取消，未执行任何操作。',
    loadError: '无法加载助手。',
    back: '历史对话',
  },
  id: {
    title: 'Asisten NOFXi',
    subtitle: 'Periksa trader Anda dan bertindak dengan konfirmasi',
    newChat: 'Percakapan baru',
    conversations: 'Percakapan',
    model: 'Model',
    emptyTitle: 'Ada yang bisa saya bantu terkait setup trading?',
    emptyBody:
      'Tanyakan trader, status berjalan, saldo, atau posisi terbuka. Menghentikan trader live selalu memerlukan konfirmasi terpisah.',
    suggestion1: 'Trader mana yang sedang berjalan?',
    suggestion2: 'Tampilkan posisi dan ringkasan akun trader saya',
    suggestion3: 'Periksa konfigurasi trader aktif saya',
    placeholder: 'Tanya NOFXi…',
    send: 'Kirim',
    thinking: 'Membaca status akun Anda…',
    noModelTitle: 'Hubungkan model AI terlebih dahulu',
    noModelBody:
      'Tambahkan dan aktifkan model kompatibel OpenAI, Gemini, atau Claude di Pengaturan. Kredensial tetap di server.',
    openSettings: 'Buka pengaturan model',
    confirm: 'Konfirmasi hentikan',
    cancel: 'Batal',
    pending: 'Menunggu konfirmasi',
    completed: 'Selesai',
    canceled: 'Dibatalkan',
    expired: 'Kedaluwarsa',
    failed: 'Gagal',
    expires: 'Berlaku hingga',
    deleteTitle: 'Hapus percakapan',
    confirmedNotice: 'Penghentian trader dikonfirmasi dan dijalankan.',
    canceledNotice: 'Tindakan dibatalkan. Tidak ada yang dijalankan.',
    loadError: 'Tidak dapat memuat asisten.',
    back: 'Percakapan',
  },
} as const

type AssistantLabels = { [Key in keyof typeof copy.en]: string }

function errorText(error: unknown): string {
  return error instanceof Error ? error.message : 'Request failed'
}

function statusLabel(status: string, labels: AssistantLabels) {
  switch (status) {
    case 'pending':
      return labels.pending
    case 'completed':
      return labels.completed
    case 'canceled':
      return labels.canceled
    case 'expired':
      return labels.expired
    case 'failed':
      return labels.failed
    default:
      return status
  }
}

export default function AssistantPage() {
  const { language } = useLanguage()
  const labels: AssistantLabels = copy[language] ?? copy.en
  const [config, setConfig] = useState<AssistantConfig | null>(null)
  const [sessions, setSessions] = useState<AssistantSession[]>([])
  const [activeSessionId, setActiveSessionId] = useState<string>()
  const [messages, setMessages] = useState<AssistantMessage[]>([])
  const [actions, setActions] = useState<AssistantAction[]>([])
  const [modelId, setModelId] = useState('')
  const [input, setInput] = useState('')
  const [loading, setLoading] = useState(false)
  const [booting, setBooting] = useState(true)
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')
  const [busyActionId, setBusyActionId] = useState('')
  const [sessionMenuOpen, setSessionMenuOpen] = useState(false)
  const endRef = useRef<HTMLDivElement>(null)

  const models = useMemo(() => config?.models ?? [], [config])

  const refreshSessions = useCallback(async () => {
    const next = await assistantApi.listSessions()
    setSessions(next)
    return next
  }, [])

  const loadSession = useCallback(async (sessionId: string) => {
    setError('')
    setNotice('')
    const [history, sessionActions] = await Promise.all([
      assistantApi.getMessages(sessionId),
      assistantApi.getActions(sessionId),
    ])
    setActiveSessionId(sessionId)
    setMessages(history)
    setActions(sessionActions)
    setSessionMenuOpen(false)
  }, [])

  useEffect(() => {
    let cancelled = false
    async function boot() {
      try {
        const [nextConfig, nextSessions] = await Promise.all([
          assistantApi.getConfig(),
          assistantApi.listSessions(),
        ])
        if (cancelled) return
        setConfig(nextConfig)
        setSessions(nextSessions)
        setModelId(
          nextConfig.default_model_id || nextConfig.models[0]?.id || ''
        )
        if (nextSessions[0]) {
          await loadSession(nextSessions[0].id)
        }
      } catch (err) {
        if (!cancelled) setError(errorText(err) || labels.loadError)
      } finally {
        if (!cancelled) setBooting(false)
      }
    }
    void boot()
    return () => {
      cancelled = true
    }
  }, [loadSession])

  useEffect(() => {
    endRef.current?.scrollIntoView({ behavior: 'smooth', block: 'end' })
  }, [messages, actions, loading])

  const startNewChat = () => {
    if (loading) return
    setActiveSessionId(undefined)
    setMessages([])
    setActions([])
    setInput('')
    setError('')
    setNotice('')
    setSessionMenuOpen(false)
  }

  const sendMessage = async (preset?: string) => {
    const message = (preset ?? input).trim()
    if (!message || loading) return
    if (!modelId) {
      setError(labels.noModelTitle)
      return
    }
    setError('')
    setNotice('')
    setInput('')
    setMessages((current) => [...current, { role: 'user', content: message }])
    setLoading(true)
    try {
      const result = await assistantApi.chat({
        session_id: activeSessionId,
        model_id: modelId,
        message,
      })
      setActiveSessionId(result.session_id)
      setMessages((current) => [
        ...current,
        { role: 'assistant', content: result.reply },
      ])
      const [nextActions] = await Promise.all([
        assistantApi.getActions(result.session_id),
        refreshSessions(),
      ])
      setActions(nextActions)
    } catch (err) {
      setError(errorText(err))
    } finally {
      setLoading(false)
    }
  }

  const handleKeyDown = (event: KeyboardEvent<HTMLTextAreaElement>) => {
    if (event.key === 'Enter' && !event.shiftKey) {
      event.preventDefault()
      void sendMessage()
    }
  }

  const handleAction = async (action: AssistantAction, confirm: boolean) => {
    setBusyActionId(action.id)
    setError('')
    setNotice('')
    try {
      const updated = confirm
        ? await assistantApi.confirmAction(action.id)
        : await assistantApi.cancelAction(action.id)
      setActions((current) =>
        current.map((item) => (item.id === action.id ? updated : item))
      )
      setNotice(confirm ? labels.confirmedNotice : labels.canceledNotice)
      await refreshSessions()
    } catch (err) {
      setError(errorText(err))
      try {
        if (activeSessionId)
          setActions(await assistantApi.getActions(activeSessionId))
      } catch {
        // The original error is more useful than a refresh failure.
      }
    } finally {
      setBusyActionId('')
    }
  }

  const deleteSession = async (sessionId: string) => {
    try {
      await assistantApi.deleteSession(sessionId)
      const next = await refreshSessions()
      if (activeSessionId === sessionId) {
        if (next[0]) await loadSession(next[0].id)
        else startNewChat()
      }
    } catch (err) {
      setError(errorText(err))
    }
  }

  if (booting) {
    return (
      <div className="min-h-[calc(100vh-4rem)] flex items-center justify-center bg-[#F1ECE2]">
        <Loader2 className="w-6 h-6 animate-spin text-nofx-gold" />
      </div>
    )
  }

  return (
    <div className="h-[calc(100vh-4rem)] min-h-[620px] flex bg-[#F1ECE2] text-[#1A1813] overflow-hidden">
      <aside className="hidden md:flex w-72 shrink-0 flex-col border-r border-black/10 bg-[#EAE3D5]">
        <div className="p-4 border-b border-black/10">
          <button
            onClick={startNewChat}
            disabled={loading}
            className="w-full flex items-center justify-center gap-2 rounded-xl bg-[#1A1813] text-[#FAF7F0] px-4 py-3 text-sm font-bold hover:bg-black disabled:opacity-50"
          >
            <MessageSquarePlus className="w-4 h-4" />
            {labels.newChat}
          </button>
        </div>
        <div className="px-4 pt-4 pb-2 text-[11px] font-bold uppercase tracking-[0.16em] text-black/45">
          {labels.conversations}
        </div>
        <div className="flex-1 overflow-y-auto px-2 pb-3 space-y-1">
          {sessions.map((session) => (
            <div
              key={session.id}
              className={`group flex items-center gap-1 rounded-xl transition-colors ${
                activeSessionId === session.id
                  ? 'bg-[#FAF7F0] shadow-sm'
                  : 'hover:bg-black/5'
              }`}
            >
              <button
                onClick={() => void loadSession(session.id)}
                className="flex-1 min-w-0 text-left px-3 py-2.5"
              >
                <div className="truncate text-sm font-semibold">
                  {session.title}
                </div>
                <div className="mt-1 flex items-center gap-1 text-[11px] text-black/45">
                  <Clock3 className="w-3 h-3" />
                  {new Date(session.updated_at).toLocaleDateString()}
                  <span>·</span>
                  {session.message_count}
                </div>
              </button>
              <button
                onClick={() => void deleteSession(session.id)}
                title={labels.deleteTitle}
                className="mr-2 p-1.5 rounded-lg opacity-0 group-hover:opacity-100 hover:bg-red-50 hover:text-red-600 transition"
              >
                <Trash2 className="w-3.5 h-3.5" />
              </button>
            </div>
          ))}
        </div>
        <div className="border-t border-black/10 p-4 flex items-center gap-2 text-[11px] text-black/50">
          <ShieldCheck className="w-3.5 h-3.5 text-emerald-600" />
          {config?.runtime || 'Google ADK Go v2'}
        </div>
      </aside>

      <section className="flex-1 min-w-0 flex flex-col">
        <header className="h-16 shrink-0 border-b border-black/10 bg-[#FAF7F0]/80 backdrop-blur px-4 sm:px-6 flex items-center justify-between gap-4">
          <div className="flex items-center gap-3 min-w-0">
            <button
              onClick={() => setSessionMenuOpen((open) => !open)}
              className="md:hidden p-2 rounded-lg hover:bg-black/5"
              aria-label={labels.conversations}
            >
              <ChevronDown className="w-5 h-5" />
            </button>
            <div className="w-9 h-9 rounded-xl bg-nofx-gold/15 border border-nofx-gold/30 flex items-center justify-center">
              <Bot className="w-5 h-5 text-[#9A6A00]" />
            </div>
            <div className="min-w-0">
              <h1 className="font-bold leading-tight truncate">
                {labels.title}
              </h1>
              <p className="text-xs text-black/50 truncate">
                {labels.subtitle}
              </p>
            </div>
          </div>
          {models.length > 0 && (
            <label className="hidden sm:flex items-center gap-2 text-xs text-black/55">
              <span>{labels.model}</span>
              <select
                value={modelId}
                onChange={(event) => setModelId(event.target.value)}
                disabled={loading}
                className="max-w-[220px] rounded-lg border border-black/15 bg-white px-2.5 py-1.5 text-xs font-semibold text-[#1A1813] outline-none focus:border-nofx-gold"
              >
                {models.map((item) => (
                  <option key={item.id} value={item.id}>
                    {item.name}
                  </option>
                ))}
              </select>
            </label>
          )}
        </header>

        {sessionMenuOpen && (
          <div className="md:hidden border-b border-black/10 bg-[#EAE3D5] p-3 flex gap-2 overflow-x-auto">
            <button
              onClick={startNewChat}
              className="shrink-0 rounded-lg bg-[#1A1813] text-white px-3 py-2 text-xs font-bold"
            >
              {labels.newChat}
            </button>
            {sessions.map((session) => (
              <button
                key={session.id}
                onClick={() => void loadSession(session.id)}
                className={`shrink-0 max-w-[180px] truncate rounded-lg px-3 py-2 text-xs ${
                  activeSessionId === session.id
                    ? 'bg-[#FAF7F0] font-bold'
                    : 'bg-black/5'
                }`}
              >
                {session.title}
              </button>
            ))}
          </div>
        )}

        <div className="flex-1 overflow-y-auto px-4 sm:px-6 py-6">
          <div className="mx-auto w-full max-w-3xl">
            {models.length === 0 ? (
              <div className="mt-16 rounded-2xl border border-black/10 bg-[#FAF7F0] p-8 text-center shadow-sm">
                <div className="mx-auto mb-4 w-12 h-12 rounded-2xl bg-nofx-gold/15 flex items-center justify-center">
                  <Bot className="w-6 h-6 text-[#9A6A00]" />
                </div>
                <h2 className="text-lg font-bold">{labels.noModelTitle}</h2>
                <p className="mx-auto mt-2 max-w-md text-sm leading-6 text-black/55">
                  {labels.noModelBody}
                </p>
                <a
                  href="/settings"
                  className="inline-flex mt-5 rounded-xl bg-[#1A1813] text-white px-4 py-2.5 text-sm font-bold hover:bg-black"
                >
                  {labels.openSettings}
                </a>
              </div>
            ) : messages.length === 0 ? (
              <div className="pt-10 sm:pt-20 text-center">
                <div className="mx-auto mb-5 w-14 h-14 rounded-2xl bg-[#1A1813] text-nofx-gold flex items-center justify-center shadow-lg">
                  <Bot className="w-7 h-7" />
                </div>
                <h2 className="text-2xl font-bold tracking-tight">
                  {labels.emptyTitle}
                </h2>
                <p className="mx-auto mt-3 max-w-xl text-sm leading-6 text-black/55">
                  {labels.emptyBody}
                </p>
                <div className="mt-8 grid gap-2 sm:grid-cols-3">
                  {[
                    labels.suggestion1,
                    labels.suggestion2,
                    labels.suggestion3,
                  ].map((suggestion) => (
                    <button
                      key={suggestion}
                      onClick={() => void sendMessage(suggestion)}
                      disabled={loading}
                      className="rounded-xl border border-black/10 bg-[#FAF7F0] px-3 py-3 text-left text-xs leading-5 font-medium hover:border-nofx-gold/60 hover:shadow-sm transition disabled:opacity-50"
                    >
                      {suggestion}
                    </button>
                  ))}
                </div>
              </div>
            ) : (
              <div className="space-y-4">
                {messages.map((message, index) => (
                  <div
                    key={`${message.timestamp || 'message'}-${index}`}
                    className={`flex ${message.role === 'user' ? 'justify-end' : 'justify-start'}`}
                  >
                    <div
                      className={`max-w-[88%] rounded-2xl px-4 py-3 text-sm leading-6 whitespace-pre-wrap break-words shadow-sm ${
                        message.role === 'user'
                          ? 'bg-[#1A1813] text-[#FAF7F0] rounded-br-md'
                          : 'bg-[#FAF7F0] border border-black/10 rounded-bl-md'
                      }`}
                    >
                      {message.content}
                    </div>
                  </div>
                ))}

                {actions.map((action) => (
                  <div
                    key={action.id}
                    className={`rounded-2xl border p-4 shadow-sm ${
                      action.status === 'pending'
                        ? 'border-amber-400/60 bg-amber-50/80'
                        : action.status === 'completed'
                          ? 'border-emerald-300/70 bg-emerald-50/70'
                          : 'border-black/10 bg-[#FAF7F0]'
                    }`}
                  >
                    <div className="flex items-start gap-3">
                      <div className="mt-0.5">
                        {action.status === 'pending' ? (
                          <AlertTriangle className="w-5 h-5 text-amber-600" />
                        ) : action.status === 'completed' ? (
                          <Check className="w-5 h-5 text-emerald-600" />
                        ) : (
                          <X className="w-5 h-5 text-black/40" />
                        )}
                      </div>
                      <div className="flex-1 min-w-0">
                        <div className="flex flex-wrap items-center gap-2">
                          <span className="font-bold text-sm">
                            {action.summary}
                          </span>
                          <span className="rounded-full bg-black/10 px-2 py-0.5 text-[10px] font-bold uppercase tracking-wide">
                            {statusLabel(action.status, labels)}
                          </span>
                        </div>
                        <p className="mt-1 text-xs leading-5 text-black/60">
                          {action.risk_notice}
                        </p>
                        {action.status === 'pending' && (
                          <div className="mt-3 flex flex-wrap items-center gap-2">
                            <button
                              onClick={() => void handleAction(action, true)}
                              disabled={busyActionId === action.id}
                              className="rounded-lg bg-red-600 px-3.5 py-2 text-xs font-bold text-white hover:bg-red-700 disabled:opacity-50 inline-flex items-center gap-1.5"
                            >
                              {busyActionId === action.id && (
                                <Loader2 className="w-3.5 h-3.5 animate-spin" />
                              )}
                              {labels.confirm}
                            </button>
                            <button
                              onClick={() => void handleAction(action, false)}
                              disabled={busyActionId === action.id}
                              className="rounded-lg border border-black/15 bg-white px-3.5 py-2 text-xs font-bold hover:bg-black/5 disabled:opacity-50"
                            >
                              {labels.cancel}
                            </button>
                            <span className="ml-auto text-[11px] text-black/45">
                              {labels.expires}{' '}
                              {new Date(action.expires_at).toLocaleTimeString(
                                [],
                                {
                                  hour: '2-digit',
                                  minute: '2-digit',
                                }
                              )}
                            </span>
                          </div>
                        )}
                        {action.error && (
                          <p className="mt-2 text-xs font-medium text-red-600">
                            {action.error}
                          </p>
                        )}
                      </div>
                    </div>
                  </div>
                ))}

                {loading && (
                  <div className="flex justify-start">
                    <div className="rounded-2xl rounded-bl-md border border-black/10 bg-[#FAF7F0] px-4 py-3 text-sm text-black/55 flex items-center gap-2 shadow-sm">
                      <Loader2 className="w-4 h-4 animate-spin text-[#9A6A00]" />
                      {labels.thinking}
                    </div>
                  </div>
                )}
              </div>
            )}
            <div ref={endRef} className="h-4" />
          </div>
        </div>

        <div className="shrink-0 border-t border-black/10 bg-[#FAF7F0]/90 backdrop-blur px-4 sm:px-6 py-4">
          <div className="mx-auto w-full max-w-3xl">
            {(error || notice) && (
              <div
                className={`mb-3 rounded-xl px-3 py-2 text-xs font-medium ${
                  error
                    ? 'bg-red-50 border border-red-200 text-red-700'
                    : 'bg-emerald-50 border border-emerald-200 text-emerald-700'
                }`}
              >
                {error || notice}
              </div>
            )}
            <div className="flex items-end gap-2 rounded-2xl border border-black/15 bg-white p-2 shadow-sm focus-within:border-nofx-gold focus-within:ring-2 focus-within:ring-nofx-gold/15">
              <textarea
                value={input}
                onChange={(event) => setInput(event.target.value)}
                onKeyDown={handleKeyDown}
                rows={1}
                maxLength={8000}
                disabled={models.length === 0 || loading}
                placeholder={labels.placeholder}
                className="min-h-[42px] max-h-36 flex-1 resize-none bg-transparent px-3 py-2.5 text-sm leading-5 outline-none placeholder:text-black/35"
              />
              <button
                onClick={() => void sendMessage()}
                disabled={!input.trim() || loading || models.length === 0}
                aria-label={labels.send}
                className="w-10 h-10 shrink-0 rounded-xl bg-[#1A1813] text-[#FAF7F0] hover:bg-black disabled:opacity-30 flex items-center justify-center transition"
              >
                {loading ? (
                  <Loader2 className="w-4 h-4 animate-spin" />
                ) : (
                  <Send className="w-4 h-4" />
                )}
              </button>
            </div>
            <div className="mt-2 flex items-center justify-between text-[10px] text-black/40 px-1">
              <span>Enter ↵ · Shift + Enter</span>
              <span className="inline-flex items-center gap-1">
                <ShieldCheck className="w-3 h-3" />
                {config?.runtime || 'Google ADK Go v2'}
              </span>
            </div>
          </div>
        </div>
      </section>
    </div>
  )
}
