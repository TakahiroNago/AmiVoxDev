import { useEffect, useRef, useState } from 'react'
import { safeGitHubUrl, type CommentDraft, type Issue } from '../api/client'
import { issueKey, type AssistantMessage, type Message, type NoticeMessage, type UserMessage } from '../types'
import { IssueCard, RepoCard } from './GitHubResults'

interface Props {
  messages: Message[]
  /** True while a request is in progress; follow-up actions are disabled. */
  busy: boolean
  /** Loads a past message into the draft so it can be edited and resent. */
  onEdit: (text: string) => void
  onShowDetail: (issue: Issue) => void
  /** Sends a follow-up request. */
  onAsk: (prompt: string) => void
  /** Asks to post a comment draft; opens the confirmation dialog. */
  onPostDraft: (draft: CommentDraft) => void
}

function EmptyState() {
  return (
    <div className="mx-auto max-w-2xl rounded-xl border border-dashed border-ink-600 p-8 text-center">
      <p className="text-sm text-slate-300">マイクボタンを押して、日本語で話しかけてください。</p>
      <ul className="mt-4 space-y-1 text-sm text-slate-500">
        <li>「Tauri で help wanted の Issue を探して」</li>
        <li>「2番目の Issue を初心者向けに説明して」</li>
        <li>「この Issue の実装方針を考えて」</li>
        <li>「この Issue にコメントする文章を作って」</li>
      </ul>
    </div>
  )
}

function UserBubble({ m, busy, onEdit }: { m: UserMessage; busy: boolean; onEdit: (text: string) => void }) {
  return (
    <li data-testid="message-user" className="flex flex-col items-end gap-1">
      <div className="max-w-[85%] whitespace-pre-wrap break-words rounded-2xl rounded-br-sm bg-accent/15 px-4 py-2 text-sm text-slate-100">
        {m.text}
      </div>
      <div className="flex items-center gap-2 text-xs text-slate-500">
        <span>{m.source === 'voice' ? '音声入力' : 'テキスト入力'}</span>
        <button
          type="button"
          onClick={() => onEdit(m.text)}
          disabled={busy}
          className="rounded px-1.5 py-0.5 text-slate-400 hover:bg-ink-700 hover:text-slate-200 disabled:opacity-40"
        >
          編集
        </button>
      </div>
    </li>
  )
}

function DraftCard({
  draft,
  busy,
  onPost,
}: {
  draft: CommentDraft
  busy: boolean
  onPost: (draft: CommentDraft) => void
}) {
  const [copied, setCopied] = useState(false)
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(draft.body)
      setCopied(true)
    } catch {
      setCopied(false)
    }
  }
  return (
    <div data-testid="comment-draft" className="rounded-lg border border-ink-600 bg-ink-800 p-3">
      <p className="text-xs text-slate-400">
        コメント案（未投稿）・
        <span className="font-mono">{issueKey(draft.repo, draft.number)}</span>
      </p>
      <pre className="mt-2 whitespace-pre-wrap break-words rounded-md bg-ink-900 p-3 font-sans text-sm text-slate-100">
        {draft.body}
      </pre>
      <div className="mt-3 flex flex-wrap gap-2">
        <button
          type="button"
          onClick={() => void copy()}
          className="rounded-md border border-ink-600 px-2.5 py-1 text-xs text-slate-200 hover:bg-ink-700"
        >
          {copied ? 'コピーしました' : 'コピー'}
        </button>
        <button
          type="button"
          disabled={busy}
          onClick={() => onPost(draft)}
          className="rounded-md border border-orange-500/60 px-2.5 py-1 text-xs text-orange-200 hover:bg-orange-500/10 disabled:opacity-40"
        >
          このコメントを投稿する…
        </button>
      </div>
    </div>
  )
}

function AssistantBlock({
  m,
  busy,
  onShowDetail,
  onAsk,
  onPostDraft,
}: { m: AssistantMessage } & Pick<Props, 'busy' | 'onShowDetail' | 'onAsk' | 'onPostDraft'>) {
  return (
    <li data-testid="message-assistant" className="flex flex-col gap-3">
      {m.streaming && (
        <p data-testid="ai-activity" className="flex items-center gap-2 text-xs text-violet-300">
          <span
            className="h-3 w-3 animate-spin rounded-full border-2 border-current border-t-transparent"
            aria-hidden="true"
          />
          {m.activity ? `${m.activity}…` : '考えています…'}
        </p>
      )}
      {m.issues.length > 0 && (
        <ul aria-label="Issue検索結果" className="grid gap-2">
          {m.issues.map((issue) => (
            <IssueCard
              key={issueKey(issue.repo, issue.number)}
              issue={issue}
              summary={m.summaries[issueKey(issue.repo, issue.number)]}
              disabled={busy}
              onShowDetail={onShowDetail}
              onAsk={onAsk}
            />
          ))}
        </ul>
      )}
      {m.repos.length > 0 && (
        <ul aria-label="リポジトリ検索結果" className="grid gap-2">
          {m.repos.map((repo) => (
            <RepoCard key={repo.full_name} repo={repo} />
          ))}
        </ul>
      )}
      {m.text !== '' && (
        // The answer is shown as plain text. It may quote untrusted GitHub
        // content, so it is never interpreted as HTML or Markdown.
        <div
          data-testid="ai-answer"
          className="max-w-[92%] whitespace-pre-wrap break-words rounded-2xl rounded-bl-sm bg-ink-800 px-4 py-3 text-sm leading-relaxed text-slate-100"
        >
          {m.text}
        </div>
      )}
      {m.drafts.map((d, i) => (
        <DraftCard key={i} draft={d} busy={busy} onPost={onPostDraft} />
      ))}
      {m.error && (
        <p
          role="alert"
          data-testid="ai-error"
          className="rounded-lg border border-red-900 bg-red-950/60 px-3 py-2 text-sm text-red-200"
        >
          {m.error}
        </p>
      )}
    </li>
  )
}

function Notice({ m }: { m: NoticeMessage }) {
  const url = safeGitHubUrl(m.url)
  return (
    <li
      data-testid="message-notice"
      className={`mx-auto rounded-full border px-4 py-1.5 text-xs ${
        m.ok ? 'border-emerald-800 bg-emerald-950/50 text-emerald-200' : 'border-ink-600 bg-ink-800 text-slate-300'
      }`}
    >
      {m.text}
      {url && (
        <a href={url} target="_blank" rel="noopener noreferrer" className="ml-2 underline">
          GitHubで開く ↗
        </a>
      )}
    </li>
  )
}

export function ChatView({ messages, busy, onEdit, onShowDetail, onAsk, onPostDraft }: Props) {
  const endRef = useRef<HTMLDivElement>(null)

  useEffect(() => {
    endRef.current?.scrollIntoView?.({ block: 'end' })
  }, [messages])

  if (messages.length === 0) return <EmptyState />

  return (
    <ol className="mx-auto flex max-w-2xl flex-col gap-4">
      {messages.map((m) => {
        switch (m.role) {
          case 'user':
            return <UserBubble key={m.id} m={m} busy={busy} onEdit={onEdit} />
          case 'assistant':
            return (
              <AssistantBlock
                key={m.id}
                m={m}
                busy={busy}
                onShowDetail={onShowDetail}
                onAsk={onAsk}
                onPostDraft={onPostDraft}
              />
            )
          case 'notice':
            return <Notice key={m.id} m={m} />
        }
      })}
      <div ref={endRef} />
    </ol>
  )
}
