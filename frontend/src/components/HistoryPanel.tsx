import type { HistoryEntry } from '../types'

function formatTime(d: Date): string {
  return d.toLocaleTimeString('ja-JP', { hour: '2-digit', minute: '2-digit', second: '2-digit' })
}

export function HistoryPanel({ entries }: { entries: HistoryEntry[] }) {
  return (
    <aside
      aria-label="操作履歴"
      className="flex h-full flex-col border-l border-ink-700 bg-ink-900"
    >
      <h2 className="border-b border-ink-700 px-4 py-3 text-sm font-semibold text-slate-200">
        操作履歴
      </h2>
      {entries.length === 0 ? (
        <p className="px-4 py-6 text-sm text-slate-500">まだ操作はありません。</p>
      ) : (
        <ol className="flex-1 space-y-1 overflow-y-auto p-2">
          {entries.map((e) => (
            <li key={e.id} className="flex items-start gap-2 rounded-md px-2 py-1.5 text-sm">
              <span
                className={`mt-1.5 h-2 w-2 shrink-0 rounded-full ${e.ok ? 'bg-emerald-400' : 'bg-red-500'}`}
                aria-label={e.ok ? '成功' : '失敗'}
              />
              <span className="min-w-0 flex-1 break-words text-slate-300">{e.label}</span>
              <time className="shrink-0 font-mono text-xs text-slate-500">{formatTime(e.at)}</time>
            </li>
          ))}
        </ol>
      )}
    </aside>
  )
}
