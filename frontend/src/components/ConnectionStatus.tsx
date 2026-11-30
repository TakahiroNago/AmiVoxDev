import type { ServiceStatus, StatusResponse } from '../api/client'

interface Props {
  status: StatusResponse | null
  error: string | null
  loading: boolean
  onRefresh: () => void
}

const SERVICES: { key: keyof StatusResponse; name: string }[] = [
  { key: 'amivoice', name: 'AmiVoice' },
  { key: 'openai', name: 'OpenAI' },
  { key: 'github', name: 'GitHub' },
]

function describe(s: ServiceStatus | undefined, failed: boolean): { text: string; dot: string } {
  if (failed) return { text: '確認不可', dot: 'bg-red-500' }
  if (!s) return { text: '確認中', dot: 'bg-slate-500 animate-pulse' }
  if (!s.configured) return { text: '未設定', dot: 'bg-amber-400' }
  if (s.connected === false) return { text: '接続エラー', dot: 'bg-red-500' }
  if (s.connected === true) return { text: '接続OK', dot: 'bg-emerald-400' }
  return { text: '設定済み', dot: 'bg-emerald-400' }
}

export function ConnectionStatus({ status, error, loading, onRefresh }: Props) {
  return (
    <div className="flex flex-wrap items-center gap-2" aria-label="接続状態">
      {SERVICES.map(({ key, name }) => {
        const s = status?.[key]
        const { text, dot } = describe(s, error !== null)
        return (
          <span
            key={key}
            data-testid={`status-${key}`}
            title={[name, s?.detail, s?.error].filter(Boolean).join(' / ')}
            className="flex items-center gap-1.5 rounded-full border border-ink-600 bg-ink-800 px-2.5 py-1 text-xs text-slate-300"
          >
            <span className={`h-2 w-2 rounded-full ${dot}`} aria-hidden="true" />
            <span className="font-medium">{name}</span>
            <span className="text-slate-400">{text}</span>
          </span>
        )
      })}
      <button
        type="button"
        onClick={onRefresh}
        disabled={loading}
        className="rounded-full border border-ink-600 px-2.5 py-1 text-xs text-slate-300 hover:bg-ink-700 disabled:opacity-50"
      >
        再確認
      </button>
    </div>
  )
}
