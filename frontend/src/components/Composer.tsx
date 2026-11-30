import type { KeyboardEvent } from 'react'

export interface DraftMeta {
  confidence: number
  elapsedMs: number
}

interface Props {
  draft: string
  /** Set when the draft came from speech recognition. */
  meta: DraftMeta | null
  disabled: boolean
  onChange: (text: string) => void
  onSubmit: () => void
  onClear: () => void
}

/** Editable draft. Recognized speech lands here and is sent only on submit. */
export function Composer({ draft, meta, disabled, onChange, onSubmit, onClear }: Props) {
  const canSubmit = !disabled && draft.trim() !== ''

  const onKeyDown = (e: KeyboardEvent<HTMLTextAreaElement>) => {
    if (e.key === 'Enter' && (e.ctrlKey || e.metaKey) && canSubmit) {
      e.preventDefault()
      onSubmit()
    }
  }

  return (
    <div className="mx-auto w-full max-w-2xl">
      <div className="mb-1 flex items-center justify-between text-xs text-slate-400">
        <label htmlFor="draft">{meta ? '認識結果（送信前に編集できます）' : 'メッセージ（キーボードでも入力できます）'}</label>
        {meta && (
          <span data-testid="draft-meta" className="font-mono">
            信頼度 {(meta.confidence * 100).toFixed(0)}% ・ 認識 {(meta.elapsedMs / 1000).toFixed(1)}秒
          </span>
        )}
      </div>
      <div className="flex items-end gap-2">
        <textarea
          id="draft"
          value={draft}
          onChange={(e) => onChange(e.target.value)}
          onKeyDown={onKeyDown}
          rows={2}
          maxLength={2000}
          placeholder="マイクで話すか、ここに入力してください"
          className="min-h-[3.25rem] flex-1 resize-y rounded-lg border border-ink-600 bg-ink-800 px-3 py-2 text-sm text-slate-100 placeholder:text-slate-500 focus:border-accent focus:outline-none"
        />
        <div className="flex flex-col gap-1">
          <button
            type="button"
            onClick={onSubmit}
            disabled={!canSubmit}
            title="Ctrl + Enter でも送信できます"
            className="rounded-lg bg-accent px-4 py-2 text-sm font-semibold text-ink-950 hover:brightness-110 disabled:cursor-not-allowed disabled:opacity-40"
          >
            送信
          </button>
          <button
            type="button"
            onClick={onClear}
            disabled={draft === ''}
            className="rounded-lg border border-ink-600 px-4 py-1 text-xs text-slate-300 hover:bg-ink-700 disabled:opacity-40"
          >
            クリア
          </button>
        </div>
      </div>
    </div>
  )
}
