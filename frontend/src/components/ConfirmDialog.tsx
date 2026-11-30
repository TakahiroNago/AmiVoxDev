import { useEffect, useRef, useState } from 'react'
import { ApiError, type PendingAction } from '../api/client'

interface Props {
  action: PendingAction
  /** Executes the write. Rejects with ApiError on failure. */
  onConfirm: (edits: { title?: string; body: string }) => Promise<void>
  onCancel: () => void
}

const OPERATION: Record<PendingAction['kind'], string> = {
  create_issue: 'Issueの作成',
  create_comment: 'Issueへのコメント投稿',
}

/**
 * The final check before anything is written to GitHub. A write happens only
 * when the user presses the execute button here: the AI cannot press it, and
 * saying "実行して" does nothing because the microphone is disabled while
 * this dialog is open.
 */
export function ConfirmDialog({ action, onConfirm, onCancel }: Props) {
  const [title, setTitle] = useState(action.title ?? '')
  const [body, setBody] = useState(action.body)
  const [submitting, setSubmitting] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const cancelRef = useRef<HTMLButtonElement>(null)

  // Focus starts on Cancel, so a stray Enter or Space cannot execute.
  useEffect(() => {
    cancelRef.current?.focus()
  }, [action.id])

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape' && !submitting) onCancel()
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [onCancel, submitting])

  const isIssue = action.kind === 'create_issue'
  const valid = isIssue ? title.trim() !== '' : body.trim() !== ''

  const execute = async () => {
    if (submitting || !valid) return
    setSubmitting(true)
    setError(null)
    try {
      await onConfirm(isIssue ? { title, body } : { body })
    } catch (err) {
      setError(err instanceof ApiError ? err.message : '実行に失敗しました。もう一度お試しください。')
      setSubmitting(false)
    }
  }

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/70 p-4">
      <div
        role="alertdialog"
        aria-modal="true"
        aria-labelledby="confirm-title"
        aria-describedby="confirm-desc"
        className="flex max-h-full w-full max-w-lg flex-col rounded-xl border border-orange-500/60 bg-ink-900 shadow-2xl"
      >
        <header className="border-b border-ink-700 px-5 py-4">
          <h2 id="confirm-title" className="text-base font-semibold text-white">
            GitHubへの書き込みの確認
          </h2>
          <p id="confirm-desc" className="mt-1 text-xs text-orange-200">
            実行すると、以下の内容があなたのアカウントでGitHubに公開されます。内容を確認してください。
          </p>
        </header>

        <div className="space-y-3 overflow-y-auto px-5 py-4 text-sm">
          <dl className="grid grid-cols-[7rem_1fr] gap-y-2">
            <dt className="text-slate-400">実行する操作</dt>
            <dd data-testid="confirm-operation" className="font-medium text-white">
              {OPERATION[action.kind]}
            </dd>
            <dt className="text-slate-400">対象リポジトリ</dt>
            <dd data-testid="confirm-repo" className="break-all font-mono text-white">
              {action.repo}
            </dd>
            <dt className="text-slate-400">対象Issue</dt>
            <dd data-testid="confirm-issue" className="font-mono text-white">
              {isIssue ? '（新規作成）' : `#${action.number}`}
            </dd>
          </dl>

          {isIssue && (
            <div>
              <label htmlFor="confirm-issue-title" className="mb-1 block text-xs text-slate-400">
                タイトル
              </label>
              <input
                id="confirm-issue-title"
                value={title}
                onChange={(e) => setTitle(e.target.value)}
                disabled={submitting}
                maxLength={256}
                className="w-full rounded-lg border border-ink-600 bg-ink-800 px-3 py-2 text-sm text-slate-100 focus:border-accent focus:outline-none"
              />
            </div>
          )}
          <div>
            <label htmlFor="confirm-body" className="mb-1 block text-xs text-slate-400">
              {isIssue ? '本文' : '投稿する文章'}（編集できます）
            </label>
            <textarea
              id="confirm-body"
              value={body}
              onChange={(e) => setBody(e.target.value)}
              disabled={submitting}
              rows={8}
              className="w-full resize-y rounded-lg border border-ink-600 bg-ink-800 px-3 py-2 font-mono text-xs text-slate-100 focus:border-accent focus:outline-none"
            />
          </div>

          {error && (
            <p role="alert" className="rounded-lg border border-red-900 bg-red-950/60 px-3 py-2 text-red-200">
              {error}
            </p>
          )}
        </div>

        <footer className="flex justify-end gap-3 border-t border-ink-700 px-5 py-4">
          <button
            ref={cancelRef}
            type="button"
            onClick={onCancel}
            disabled={submitting}
            className="rounded-lg border border-ink-600 px-4 py-2 text-sm text-slate-200 hover:bg-ink-700 disabled:opacity-40"
          >
            キャンセル
          </button>
          <button
            type="button"
            onClick={() => void execute()}
            disabled={submitting || !valid}
            className="rounded-lg bg-orange-500 px-4 py-2 text-sm font-semibold text-white hover:bg-orange-400 disabled:cursor-not-allowed disabled:opacity-40"
          >
            {submitting ? '実行中…' : '実行する'}
          </button>
        </footer>
      </div>
    </div>
  )
}
