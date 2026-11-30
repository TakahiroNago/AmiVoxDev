import { useCallback, useEffect, useReducer, useRef, useState } from 'react'
import {
  ApiError,
  cancelAction,
  confirmAction,
  fetchStatus,
  isAbortError,
  proposeAction,
  streamChat,
  transcribe,
  type AgentEvent,
  type CommentDraft,
  type Issue,
  type PendingAction,
  type StatusResponse,
} from './api/client'
import { ChatView } from './components/ChatView'
import { Composer, type DraftMeta } from './components/Composer'
import { ConfirmDialog } from './components/ConfirmDialog'
import { ConnectionStatus } from './components/ConnectionStatus'
import { HistoryPanel } from './components/HistoryPanel'
import { IssueDetailPanel } from './components/IssueDetailPanel'
import { MicButton } from './components/MicButton'
import { issueKey, type AssistantMessage, type HistoryEntry, type Message } from './types'
import { RecorderError, useRecorder } from './voice/useRecorder'
import { initialVoiceMachine, isBusy, voiceReducer } from './voice/voiceMachine'

const MAX_HISTORY = 50
const AUTO_SEND_KEY = 'amivoxdev.autoSend'

/** Tools whose results are bookkeeping and not worth a history line. */
const SILENT_TOOLS = new Set(['attach_issue_summaries'])

let idCounter = 0
function nextId(prefix: string): string {
  idCounter += 1
  return `${prefix}-${idCounter}`
}

function userMessage(err: unknown, fallback: string): string {
  if (err instanceof ApiError || err instanceof RecorderError) return err.message
  return fallback
}

function loadAutoSend(): boolean {
  try {
    return localStorage.getItem(AUTO_SEND_KEY) === '1'
  } catch {
    return false
  }
}

function newAssistantMessage(): AssistantMessage {
  return {
    id: nextId('m'),
    role: 'assistant',
    text: '',
    streaming: true,
    activity: null,
    issues: [],
    repos: [],
    summaries: {},
    drafts: [],
    error: null,
  }
}

/** Applies one stream event to the assistant message being built. */
function applyEvent(m: AssistantMessage, ev: AgentEvent): AssistantMessage {
  switch (ev.type) {
    case 'tool_start':
      return { ...m, activity: ev.label ?? null }
    case 'text_delta':
      return { ...m, activity: null, text: m.text + (ev.delta ?? '') }
    case 'tool_result': {
      const next = { ...m, activity: null }
      if (ev.issues) {
        const seen = new Set(m.issues.map((i) => issueKey(i.repo, i.number)))
        next.issues = [...m.issues, ...ev.issues.filter((i) => !seen.has(issueKey(i.repo, i.number)))]
      }
      if (ev.repos) {
        const seen = new Set(m.repos.map((r) => r.full_name))
        next.repos = [...m.repos, ...ev.repos.filter((r) => !seen.has(r.full_name))]
      }
      if (ev.summaries) {
        next.summaries = { ...m.summaries }
        for (const s of ev.summaries) next.summaries[issueKey(s.repo, s.number)] = s.summary
      }
      if (ev.draft) next.drafts = [...m.drafts, ev.draft]
      return next
    }
    case 'error':
      return { ...m, error: ev.message ?? 'AIの処理中にエラーが発生しました。' }
    default:
      return m
  }
}

export default function App() {
  const [status, setStatus] = useState<StatusResponse | null>(null)
  const [statusError, setStatusError] = useState<string | null>(null)
  const [statusLoading, setStatusLoading] = useState(false)

  const [voice, dispatch] = useReducer(voiceReducer, initialVoiceMachine)
  const [draft, setDraft] = useState('')
  const [draftMeta, setDraftMeta] = useState<DraftMeta | null>(null)
  const [messages, setMessages] = useState<Message[]>([])
  const [history, setHistory] = useState<HistoryEntry[]>([])
  const [pending, setPending] = useState<PendingAction[]>([])
  const [detailIssue, setDetailIssue] = useState<Issue | null>(null)
  const [autoSend, setAutoSend] = useState(loadAutoSend)

  const sessionRef = useRef('')
  /** Aborts the request in flight (recognition or AI processing). */
  const abortRef = useRef<AbortController | null>(null)

  const addHistory = useCallback((label: string, ok = true) => {
    setHistory((h) => [{ id: nextId('h'), label, at: new Date(), ok }, ...h].slice(0, MAX_HISTORY))
  }, [])

  const loadStatus = useCallback(async (signal?: AbortSignal) => {
    setStatusLoading(true)
    try {
      const s = await fetchStatus(signal)
      setStatus(s)
      setStatusError(null)
    } catch (err) {
      if (signal?.aborted) return
      setStatusError(userMessage(err, '接続状態を取得できませんでした。'))
    } finally {
      if (!signal?.aborted) setStatusLoading(false)
    }
  }, [])

  useEffect(() => {
    const ctrl = new AbortController()
    void loadStatus(ctrl.signal)
    return () => ctrl.abort()
  }, [loadStatus])

  /** Sends text to the agent and renders the streamed answer. */
  const send = useCallback(
    async (rawText: string, source: 'voice' | 'text') => {
      const text = rawText.trim()
      if (text === '') return

      const assistant = newAssistantMessage()
      setMessages((ms) => [...ms, { id: nextId('m'), role: 'user', text, source }, assistant])
      dispatch({ type: 'SUBMIT' })

      const update = (fn: (m: AssistantMessage) => AssistantMessage) =>
        setMessages((ms) => ms.map((m) => (m.id === assistant.id && m.role === 'assistant' ? fn(m) : m)))

      const ctrl = new AbortController()
      abortRef.current = ctrl
      let failed: string | null = null
      let needsConfirmation = false

      try {
        await streamChat(
          sessionRef.current,
          text,
          (ev) => {
            if (ctrl.signal.aborted) return
            if (ev.type === 'session' && ev.session_id) {
              sessionRef.current = ev.session_id
              return
            }
            if (ev.type === 'error') failed = ev.message ?? 'AIの処理中にエラーが発生しました。'
            if (ev.type === 'tool_result') {
              if (ev.label && !SILENT_TOOLS.has(ev.tool ?? '')) addHistory(ev.label, ev.ok !== false)
              if (ev.action) {
                const action = ev.action
                needsConfirmation = true
                setPending((p) => [...p, action])
                dispatch({ type: 'NEED_CONFIRMATION' })
              }
            }
            update((m) => applyEvent(m, ev))
          },
          ctrl.signal,
        )
      } catch (err) {
        if (ctrl.signal.aborted || isAbortError(err)) {
          update((m) => ({ ...m, streaming: false, activity: null }))
          return
        }
        failed = userMessage(err, 'AIの処理に失敗しました。もう一度お試しください。')
        update((m) => ({ ...m, error: failed }))
      } finally {
        if (abortRef.current === ctrl) abortRef.current = null
      }

      update((m) => ({ ...m, streaming: false, activity: null }))
      if (failed !== null) {
        // The error is shown in the conversation; a pending confirmation,
        // if any, stays open and keeps the state.
        if (!needsConfirmation) dispatch({ type: 'FAIL', message: failed })
        addHistory('AIの処理に失敗', false)
        return
      }
      dispatch({ type: 'DONE' })
    },
    [addHistory],
  )

  const stopAndTranscribe = useCallback(
    async (recorder: { stop: () => Promise<Blob> }, sendAfter: boolean) => {
      dispatch({ type: 'RECORD_STOP' })
      const ctrl = new AbortController()
      abortRef.current = ctrl
      let recognized: string | null = null
      try {
        const audio = await recorder.stop()
        if (ctrl.signal.aborted) return
        if (audio.size === 0) {
          throw new RecorderError('音声が録音されませんでした。マイクが有効か確認して、もう一度お試しください。')
        }
        const res = await transcribe(audio, ctrl.signal)
        if (ctrl.signal.aborted) return
        recognized = res.text
        dispatch({ type: 'TRANSCRIBED' })
        addHistory(`音声認識: ${res.text}`)
        if (!sendAfter) {
          setDraft(res.text)
          setDraftMeta({ confidence: res.confidence, elapsedMs: res.elapsed_ms })
        }
      } catch (err) {
        if (ctrl.signal.aborted || isAbortError(err)) return
        dispatch({ type: 'FAIL', message: userMessage(err, '音声認識に失敗しました。もう一度お試しください。') })
        addHistory('音声認識に失敗', false)
      } finally {
        if (abortRef.current === ctrl) abortRef.current = null
      }
      if (sendAfter && recognized !== null) await send(recognized, 'voice')
    },
    [addHistory, send],
  )

  const autoSendRef = useRef(autoSend)
  autoSendRef.current = autoSend
  const recorderRef = useRef<ReturnType<typeof useRecorder> | null>(null)
  const recorder = useRecorder(() => {
    // Reached the maximum length: stop and recognize what we have.
    if (recorderRef.current) void stopAndTranscribe(recorderRef.current, autoSendRef.current)
  })
  recorderRef.current = recorder

  const handleStart = useCallback(async () => {
    if (isBusy(voice.state)) return
    try {
      await recorder.start()
      dispatch({ type: 'RECORD_START' })
    } catch (err) {
      dispatch({ type: 'FAIL', message: userMessage(err, '録音を開始できませんでした。') })
    }
  }, [recorder, voice.state])

  const handleStop = useCallback(() => {
    if (voice.state !== 'recording') return
    void stopAndTranscribe(recorder, autoSend)
  }, [autoSend, recorder, stopAndTranscribe, voice.state])

  const handleCancel = useCallback(() => {
    if (voice.state === 'recording') {
      recorder.cancel()
      dispatch({ type: 'RECORD_CANCEL' })
      return
    }
    abortRef.current?.abort()
    abortRef.current = null
    dispatch({ type: 'CANCEL' })
  }, [recorder, voice.state])

  const handleSubmit = useCallback(() => {
    if (draft.trim() === '' || isBusy(voice.state)) return
    const source = draftMeta ? 'voice' : 'text'
    const text = draft
    setDraft('')
    setDraftMeta(null)
    void send(text, source)
  }, [draft, draftMeta, send, voice.state])

  const handleAsk = useCallback(
    (prompt: string) => {
      if (isBusy(voice.state)) return
      void send(prompt, 'text')
    },
    [send, voice.state],
  )

  const handleClear = useCallback(() => {
    setDraft('')
    setDraftMeta(null)
  }, [])

  const handleEdit = useCallback((text: string) => {
    setDraft(text)
    setDraftMeta(null)
    document.getElementById('draft')?.focus()
  }, [])

  const addNotice = useCallback((ok: boolean, text: string, url?: string) => {
    setMessages((ms) => [...ms, { id: nextId('m'), role: 'notice', ok, text, url }])
  }, [])

  const handlePostDraft = useCallback(
    async (d: CommentDraft) => {
      if (isBusy(voice.state)) return
      try {
        const action = await proposeAction({ kind: 'create_comment', repo: d.repo, number: d.number, body: d.body })
        setPending((p) => [...p, action])
        dispatch({ type: 'NEED_CONFIRMATION' })
      } catch (err) {
        dispatch({ type: 'FAIL', message: userMessage(err, '投稿の準備に失敗しました。') })
      }
    },
    [voice.state],
  )

  const current = pending[0] ?? null
  const pendingRef = useRef(pending)
  pendingRef.current = pending

  /** Removes the dialog's action and leaves the waiting state once none remain. */
  const resolveCurrent = useCallback((id: string) => {
    const rest = pendingRef.current.filter((a) => a.id !== id)
    pendingRef.current = rest
    setPending(rest)
    if (rest.length === 0) dispatch({ type: 'CONFIRMATION_RESOLVED' })
  }, [])

  const handleConfirm = useCallback(
    async (edits: { title?: string; body: string }) => {
      if (!current) return
      const target =
        current.kind === 'create_issue' ? current.repo : issueKey(current.repo, current.number ?? 0)
      try {
        const res = await confirmAction(current.id, edits)
        const done = res.kind === 'create_issue' ? 'Issueを作成しました' : 'コメントを投稿しました'
        addNotice(true, `${done}: ${issueKey(res.repo, res.number)}`, res.url)
        addHistory(`${res.kind === 'create_issue' ? 'Issue作成' : 'コメント投稿'}: ${issueKey(res.repo, res.number)}`)
        resolveCurrent(current.id)
      } catch (err) {
        addHistory(`書き込みに失敗: ${target}`, false)
        if (err instanceof ApiError && (err.code === 'action_not_found' || err.code === 'github_write_unknown')) {
          // Nothing left to retry: close the dialog and report in the chat.
          addNotice(false, err.message)
          resolveCurrent(current.id)
          return
        }
        throw err // the dialog shows the message and stays open for a retry
      }
    },
    [addHistory, addNotice, current, resolveCurrent],
  )

  const handleReject = useCallback(() => {
    if (!current) return
    void cancelAction(current.id)
    addNotice(false, 'GitHubへの書き込みをキャンセルしました。')
    addHistory('書き込みをキャンセル')
    resolveCurrent(current.id)
  }, [addHistory, addNotice, current, resolveCurrent])

  const handleNewConversation = useCallback(() => {
    abortRef.current?.abort()
    abortRef.current = null
    sessionRef.current = ''
    setMessages([])
    pendingRef.current.forEach((a) => void cancelAction(a.id))
    pendingRef.current = []
    setPending([])
    setDraft('')
    setDraftMeta(null)
    dispatch({ type: 'RESET' })
  }, [])

  const toggleAutoSend = useCallback((on: boolean) => {
    setAutoSend(on)
    try {
      localStorage.setItem(AUTO_SEND_KEY, on ? '1' : '0')
    } catch {
      // The setting simply does not persist.
    }
  }, [])

  const busy = isBusy(voice.state)

  return (
    <div className="flex h-full flex-col">
      <header className="flex flex-wrap items-center justify-between gap-3 border-b border-ink-700 bg-ink-900 px-5 py-3">
        <div className="flex items-center gap-3">
          <div
            aria-hidden="true"
            className="flex h-9 w-9 items-center justify-center rounded-lg bg-accent/15 font-mono text-sm font-bold text-accent"
          >
            AV
          </div>
          <div>
            <h1 className="text-base font-semibold leading-tight text-white">AmiVoxDev</h1>
            <p className="text-xs text-slate-400">声で動かす GitHub AI アシスタント</p>
          </div>
        </div>
        <ConnectionStatus
          status={status}
          error={statusError}
          loading={statusLoading}
          onRefresh={() => void loadStatus()}
        />
      </header>

      {statusError && (
        <div role="alert" className="border-b border-red-900 bg-red-950/60 px-5 py-2 text-sm text-red-200">
          {statusError}
        </div>
      )}

      <div className="grid min-h-0 flex-1 grid-cols-1 lg:grid-cols-[1fr_18rem]">
        <main className="flex min-h-0 flex-col">
          <section aria-label="会話" className="flex-1 overflow-y-auto px-5 py-6">
            <ChatView
              messages={messages}
              busy={busy}
              onEdit={handleEdit}
              onShowDetail={setDetailIssue}
              onAsk={handleAsk}
              onPostDraft={(d) => void handlePostDraft(d)}
            />
          </section>

          <section aria-label="音声入力" className="space-y-4 border-t border-ink-700 bg-ink-900 px-5 py-4">
            {voice.error && (
              <div
                role="alert"
                data-testid="voice-error"
                className="mx-auto flex max-w-2xl items-start justify-between gap-3 rounded-lg border border-red-900 bg-red-950/60 px-4 py-2 text-sm text-red-200"
              >
                <span>{voice.error}</span>
                <button
                  type="button"
                  onClick={() => dispatch({ type: 'RESET' })}
                  className="shrink-0 text-xs text-red-300 underline hover:text-red-100"
                >
                  閉じる
                </button>
              </div>
            )}
            <MicButton
              state={voice.state}
              level={recorder.level}
              elapsedMs={recorder.elapsedMs}
              onStart={() => void handleStart()}
              onStop={handleStop}
              onCancel={handleCancel}
            />
            <Composer
              draft={draft}
              meta={draftMeta}
              disabled={busy}
              onChange={setDraft}
              onSubmit={handleSubmit}
              onClear={handleClear}
            />
            <div className="mx-auto flex max-w-2xl items-center justify-between text-xs text-slate-400">
              <label className="flex cursor-pointer items-center gap-2">
                <input
                  type="checkbox"
                  checked={autoSend}
                  onChange={(e) => toggleAutoSend(e.target.checked)}
                  className="h-3.5 w-3.5 accent-sky-400"
                />
                認識結果を確認せずに自動で送信する
              </label>
              <button
                type="button"
                onClick={handleNewConversation}
                disabled={voice.state === 'recording' || voice.state === 'transcribing'}
                className="rounded px-2 py-1 hover:bg-ink-700 hover:text-slate-200 disabled:opacity-40"
              >
                新しい会話
              </button>
            </div>
          </section>
        </main>
        <div className="hidden min-h-0 lg:block">
          <HistoryPanel entries={history} />
        </div>
      </div>

      {detailIssue && <IssueDetailPanel issue={detailIssue} onClose={() => setDetailIssue(null)} />}
      {current && <ConfirmDialog key={current.id} action={current} onConfirm={handleConfirm} onCancel={handleReject} />}
    </div>
  )
}
