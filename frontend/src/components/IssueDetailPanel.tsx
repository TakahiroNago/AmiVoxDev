import { useEffect, useState } from 'react'
import { ApiError, fetchIssueDetail, safeGitHubUrl, type Issue, type IssueDetail } from '../api/client'
import { formatDate } from './GitHubResults'

interface Props {
  issue: Issue
  onClose: () => void
}

/**
 * Shows an issue's body and comments. The text comes from GitHub and is
 * untrusted, so it is rendered as plain text and never as HTML or Markdown.
 */
export function IssueDetailPanel({ issue, onClose }: Props) {
  const [detail, setDetail] = useState<IssueDetail | null>(null)
  const [error, setError] = useState<string | null>(null)

  useEffect(() => {
    const ctrl = new AbortController()
    setDetail(null)
    setError(null)
    fetchIssueDetail(issue.repo, issue.number, ctrl.signal)
      .then(setDetail)
      .catch((err: unknown) => {
        if (ctrl.signal.aborted) return
        setError(err instanceof ApiError ? err.message : 'Issueの詳細を取得できませんでした。')
      })
    return () => ctrl.abort()
  }, [issue.repo, issue.number])

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') onClose()
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [onClose])

  const url = safeGitHubUrl(issue.url)

  return (
    <div className="fixed inset-0 z-40 flex justify-end bg-black/60" onClick={onClose}>
      <div
        role="dialog"
        aria-modal="true"
        aria-label="Issue詳細"
        onClick={(e) => e.stopPropagation()}
        className="flex h-full w-full max-w-xl flex-col border-l border-ink-600 bg-ink-900 shadow-2xl"
      >
        <header className="flex items-start justify-between gap-3 border-b border-ink-700 px-5 py-4">
          <div className="min-w-0">
            <p className="font-mono text-xs text-slate-400">
              {issue.repo}#{issue.number}
            </p>
            <h2 className="mt-1 break-words text-base font-semibold text-white">{issue.title}</h2>
          </div>
          <button
            type="button"
            onClick={onClose}
            className="shrink-0 rounded-md border border-ink-600 px-2.5 py-1 text-xs text-slate-300 hover:bg-ink-700"
          >
            閉じる
          </button>
        </header>

        <div className="flex-1 space-y-4 overflow-y-auto px-5 py-4 text-sm">
          {error && (
            <p role="alert" className="rounded-lg border border-red-900 bg-red-950/60 px-3 py-2 text-red-200">
              {error}
            </p>
          )}
          {!detail && !error && <p className="text-slate-400">読み込み中…</p>}
          {detail && (
            <>
              <dl className="grid grid-cols-[5rem_1fr] gap-y-1 text-xs text-slate-300">
                <dt className="text-slate-500">作成者</dt>
                <dd>{detail.author || '不明'}</dd>
                <dt className="text-slate-500">状態</dt>
                <dd>{detail.state === 'open' ? 'Open' : 'Closed'}</dd>
                <dt className="text-slate-500">作成日</dt>
                <dd>{formatDate(detail.created_at)}</dd>
                <dt className="text-slate-500">更新日</dt>
                <dd>{formatDate(detail.updated_at)}</dd>
                <dt className="text-slate-500">ラベル</dt>
                <dd>{detail.labels.length > 0 ? detail.labels.join('、') : 'なし'}</dd>
              </dl>
              {url && (
                <a
                  href={url}
                  target="_blank"
                  rel="noopener noreferrer"
                  className="inline-block text-xs text-accent hover:underline"
                >
                  GitHubで開く ↗
                </a>
              )}
              <section>
                <h3 className="mb-1 text-xs font-semibold text-slate-400">本文</h3>
                <pre
                  data-testid="issue-body"
                  className="whitespace-pre-wrap break-words rounded-lg bg-ink-800 p-3 font-sans text-sm text-slate-200"
                >
                  {detail.body || '（本文なし）'}
                </pre>
                {detail.body_truncated && (
                  <p className="mt-1 text-xs text-amber-300">本文が長いため途中まで表示しています。</p>
                )}
              </section>
              <section>
                <h3 className="mb-1 text-xs font-semibold text-slate-400">
                  コメント（全{detail.comments}件中 {detail.comment_list.length}件）
                </h3>
                {detail.comment_list.length === 0 ? (
                  <p className="text-xs text-slate-500">コメントはありません。</p>
                ) : (
                  <ol className="space-y-2">
                    {detail.comment_list.map((c, i) => (
                      <li key={i} className="rounded-lg bg-ink-800 p-3">
                        <p className="mb-1 text-xs text-slate-400">
                          {c.author || '不明'} ・ {formatDate(c.created_at)}
                        </p>
                        <pre className="whitespace-pre-wrap break-words font-sans text-sm text-slate-200">{c.body}</pre>
                      </li>
                    ))}
                  </ol>
                )}
              </section>
            </>
          )}
        </div>
      </div>
    </div>
  )
}
