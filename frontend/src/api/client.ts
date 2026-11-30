// Thin client for the AmiVoxDev backend. Every call goes to /api on the
// page's own origin; the backend holds all API keys.

export interface ServiceStatus {
  /** A key or token is set. */
  configured: boolean
  /** Result of a live check, or null when none was made. */
  connected?: boolean | null
  detail?: string
  error?: string
}

export interface Issue {
  repo: string
  number: number
  title: string
  state: string
  url: string
  labels: string[]
  author: string
  comments: number
  created_at: string
  updated_at: string
}

export interface IssueComment {
  author: string
  body: string
  created_at: string
  url: string
}

export interface IssueDetail extends Issue {
  body: string
  body_truncated: boolean
  comment_list: IssueComment[]
}

export interface Repository {
  full_name: string
  description: string
  url: string
  language: string
  stars: number
  forks: number
  open_issues: number
  topics: string[]
  license: string
  archived: boolean
  pushed_at: string
  updated_at: string
}

export interface StatusResponse {
  amivoice: ServiceStatus
  openai: ServiceStatus
  github: ServiceStatus
}

/** An error whose message is Japanese text that is safe to show to the user. */
export class ApiError extends Error {
  readonly code: string
  readonly status: number

  constructor(message: string, code: string, status: number) {
    super(message)
    this.name = 'ApiError'
    this.code = code
    this.status = status
  }
}

const NETWORK_ERROR_MESSAGE =
  'サーバーに接続できませんでした。バックエンドが起動しているか確認してください。'

export async function request<T>(path: string, init?: RequestInit): Promise<T> {
  let res: Response
  try {
    res = await fetch(path, init)
  } catch (err) {
    if (err instanceof DOMException && err.name === 'AbortError') throw err
    throw new ApiError(NETWORK_ERROR_MESSAGE, 'network_error', 0)
  }
  if (!res.ok) {
    throw await toApiError(res)
  }
  return (await res.json()) as T
}

export async function toApiError(res: Response): Promise<ApiError> {
  let code = 'http_error'
  let message = `サーバーがエラーを返しました（HTTP ${res.status}）。`
  try {
    const body = (await res.json()) as { error?: { code?: string; message?: string } }
    if (body.error?.message) message = body.error.message
    if (body.error?.code) code = body.error.code
  } catch {
    // Non-JSON error body: keep the generic message.
  }
  return new ApiError(message, code, res.status)
}

export function fetchStatus(signal?: AbortSignal): Promise<StatusResponse> {
  return request<StatusResponse>('/api/status', { signal })
}

export interface TranscribeResponse {
  text: string
  confidence: number
  /** Time the backend spent waiting for AmiVoice, in milliseconds. */
  elapsed_ms: number
  audio_bytes: number
}

/** Sends recorded audio for recognition. The audio is not stored anywhere. */
export function transcribe(audio: Blob, signal?: AbortSignal): Promise<TranscribeResponse> {
  // Strip codec parameters: the backend validates the bare media type.
  const contentType = (audio.type || 'audio/webm').split(';')[0].trim()
  return request<TranscribeResponse>('/api/transcribe', {
    method: 'POST',
    headers: { 'Content-Type': contentType },
    body: audio,
    signal,
  })
}

export interface IssueSummary {
  repo: string
  number: number
  summary: string
}

export interface CommentDraft {
  repo: string
  number: number
  body: string
}

export type ActionKind = 'create_issue' | 'create_comment'

/** A GitHub write waiting for the user's approval. */
export interface PendingAction {
  id: string
  kind: ActionKind
  repo: string
  number?: number
  title?: string
  body: string
  expires_at: string
}

export interface ActionResult {
  kind: ActionKind
  repo: string
  number: number
  url: string
}

/** One event of the chat stream. */
export interface AgentEvent {
  type: 'session' | 'tool_start' | 'tool_result' | 'text_delta' | 'error' | 'done'
  session_id?: string
  delta?: string
  tool?: string
  label?: string
  ok?: boolean
  message?: string
  issues?: Issue[]
  repos?: Repository[]
  summaries?: IssueSummary[]
  draft?: CommentDraft
  action?: PendingAction
}

const JSON_HEADERS = { 'Content-Type': 'application/json' }

/**
 * Sends a message to the agent and reports its progress event by event.
 * Resolves when the stream ends; rejects with ApiError or AbortError.
 */
export async function streamChat(
  sessionId: string,
  message: string,
  onEvent: (ev: AgentEvent) => void,
  signal?: AbortSignal,
): Promise<void> {
  let res: Response
  try {
    res = await fetch('/api/chat', {
      method: 'POST',
      headers: JSON_HEADERS,
      body: JSON.stringify({ session_id: sessionId, message }),
      signal,
    })
  } catch (err) {
    if (isAbortError(err)) throw err
    throw new ApiError(NETWORK_ERROR_MESSAGE, 'network_error', 0)
  }
  if (!res.ok) throw await toApiError(res)
  if (!res.body) throw new ApiError('サーバーから応答を受信できませんでした。', 'no_stream', res.status)

  const reader = res.body.getReader()
  const onAbort = () => void reader.cancel().catch(() => undefined)
  signal?.addEventListener('abort', onAbort)

  const decoder = new TextDecoder()
  let buffer = ''
  const dispatch = (block: string) => {
    for (const line of block.split('\n')) {
      if (!line.startsWith('data:')) continue
      try {
        onEvent(JSON.parse(line.slice(5).trim()) as AgentEvent)
      } catch {
        // Ignore a malformed event rather than abandon the whole answer.
      }
    }
  }

  try {
    for (;;) {
      const { done, value } = await reader.read()
      if (done) break
      buffer += decoder.decode(value, { stream: true })
      let end: number
      while ((end = buffer.indexOf('\n\n')) >= 0) {
        dispatch(buffer.slice(0, end))
        buffer = buffer.slice(end + 2)
      }
    }
    if (buffer.trim() !== '') dispatch(buffer)
  } catch (err) {
    if (signal?.aborted) throw new DOMException('aborted', 'AbortError')
    if (isAbortError(err)) throw err
    throw new ApiError('応答の受信中に接続が切れました。もう一度お試しください。', 'stream_error', 0)
  } finally {
    signal?.removeEventListener('abort', onAbort)
  }
  if (signal?.aborted) throw new DOMException('aborted', 'AbortError')
}

/** Registers a write for confirmation. Nothing is written to GitHub. */
export function proposeAction(draft: {
  kind: ActionKind
  repo: string
  number?: number
  title?: string
  body: string
}): Promise<PendingAction> {
  return request<PendingAction>('/api/actions', {
    method: 'POST',
    headers: JSON_HEADERS,
    body: JSON.stringify(draft),
  })
}

/** Executes a pending write. Call only from the confirmation dialog's execute button. */
export function confirmAction(id: string, edits: { title?: string; body: string }): Promise<ActionResult> {
  return request<ActionResult>(`/api/actions/${encodeURIComponent(id)}/confirm`, {
    method: 'POST',
    headers: JSON_HEADERS,
    body: JSON.stringify({ confirm: true, ...edits }),
  })
}

export async function cancelAction(id: string): Promise<void> {
  try {
    await fetch(`/api/actions/${encodeURIComponent(id)}/cancel`, {
      method: 'POST',
      headers: JSON_HEADERS,
      body: '{}',
    })
  } catch {
    // The proposal expires on its own; a failed cancel needs no handling.
  }
}

const REPO_PATTERN = /^[A-Za-z0-9-]+\/[A-Za-z0-9._-]+$/

export function fetchIssueDetail(repo: string, number: number, signal?: AbortSignal): Promise<IssueDetail> {
  if (!REPO_PATTERN.test(repo) || !Number.isInteger(number) || number <= 0) {
    return Promise.reject(new ApiError('Issueの指定が正しくありません。', 'invalid_parameter', 0))
  }
  return request<IssueDetail>(`/api/github/repos/${repo}/issues/${number}`, { signal })
}

/**
 * Returns the URL only if it points at github.com over HTTPS. Data from the
 * API is untrusted, so anything else is never turned into a link.
 */
export function safeGitHubUrl(url: string | undefined): string | null {
  if (!url) return null
  try {
    const u = new URL(url)
    return u.protocol === 'https:' && u.hostname === 'github.com' ? u.toString() : null
  } catch {
    return null
  }
}

export function isAbortError(err: unknown): boolean {
  return err instanceof DOMException && err.name === 'AbortError'
}
