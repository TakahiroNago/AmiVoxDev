import { VOICE_STATE_LABEL, type VoiceState } from '../types'

interface Props {
  state: VoiceState
  level: number
  elapsedMs: number
  disabled?: boolean
  onStart: () => void
  onStop: () => void
  onCancel: () => void
}

const RING: Record<VoiceState, string> = {
  idle: 'bg-accent text-ink-950 hover:brightness-110',
  recording: 'bg-red-500 text-white',
  transcribing: 'bg-amber-400 text-ink-950',
  processing: 'bg-violet-500 text-white',
  waiting_confirmation: 'bg-orange-500 text-white',
  completed: 'bg-accent text-ink-950 hover:brightness-110',
  error: 'bg-accent text-ink-950 hover:brightness-110',
}

const STATUS_TEXT: Record<VoiceState, string> = {
  idle: 'text-slate-400',
  recording: 'text-red-400',
  transcribing: 'text-amber-300',
  processing: 'text-violet-300',
  waiting_confirmation: 'text-orange-300',
  completed: 'text-emerald-400',
  error: 'text-red-400',
}

function MicIcon() {
  return (
    <svg viewBox="0 0 24 24" className="h-8 w-8" fill="none" stroke="currentColor" strokeWidth="2" aria-hidden="true">
      <rect x="9" y="3" width="6" height="11" rx="3" />
      <path d="M5 11a7 7 0 0 0 14 0M12 18v3" strokeLinecap="round" />
    </svg>
  )
}

function StopIcon() {
  return (
    <svg viewBox="0 0 24 24" className="h-7 w-7" fill="currentColor" aria-hidden="true">
      <rect x="6" y="6" width="12" height="12" rx="2" />
    </svg>
  )
}

function Spinner() {
  return (
    <span
      className="h-7 w-7 animate-spin rounded-full border-[3px] border-current border-t-transparent"
      aria-hidden="true"
    />
  )
}

function formatElapsed(ms: number): string {
  const s = Math.floor(ms / 1000)
  return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, '0')}`
}

/** Bars that follow the microphone input level while recording. */
function LevelMeter({ level }: { level: number }) {
  const weights = [0.4, 0.7, 1, 0.7, 0.4]
  return (
    <div className="flex h-6 items-center gap-1" data-testid="level-meter" aria-hidden="true">
      {weights.map((w, i) => (
        <span
          key={i}
          className="w-1 rounded-full bg-red-400 transition-[height] duration-75"
          style={{ height: `${Math.max(12, Math.min(100, level * w * 100))}%` }}
        />
      ))}
    </div>
  )
}

export function MicButton({ state, level, elapsedMs, disabled, onStart, onStop, onCancel }: Props) {
  const recording = state === 'recording'
  const working = state === 'transcribing' || state === 'processing' || state === 'waiting_confirmation'

  return (
    <div className="flex flex-col items-center gap-2">
      <div className="flex items-center gap-4">
        <div className="flex w-24 justify-end">{recording && <LevelMeter level={level} />}</div>
        <div className="relative">
          {recording && (
            <span
              className="absolute inset-0 rounded-full bg-red-500/40"
              style={{ transform: `scale(${1 + level * 0.6})`, transition: 'transform 75ms linear' }}
              aria-hidden="true"
            />
          )}
          <button
            type="button"
            onClick={recording ? onStop : onStart}
            disabled={disabled || working}
            aria-label={recording ? '録音を停止して認識する' : '音声入力を開始'}
            aria-pressed={recording}
            className={`relative flex h-20 w-20 items-center justify-center rounded-full shadow-lg transition focus:outline-none focus-visible:ring-4 focus-visible:ring-accent/50 disabled:cursor-not-allowed disabled:opacity-80 ${RING[state]}`}
          >
            {recording ? <StopIcon /> : working ? <Spinner /> : <MicIcon />}
          </button>
        </div>
        <div className="w-24">
          {(recording || state === 'transcribing' || state === 'processing') && (
            <button
              type="button"
              onClick={onCancel}
              className="rounded-md border border-ink-600 px-3 py-1.5 text-sm text-slate-300 hover:bg-ink-700"
            >
              キャンセル
            </button>
          )}
        </div>
      </div>
      <p role="status" data-testid="voice-state" className={`text-sm font-medium ${STATUS_TEXT[state]}`}>
        {VOICE_STATE_LABEL[state]}
        {recording && <span className="ml-2 font-mono text-xs">{formatElapsed(elapsedMs)}</span>}
      </p>
    </div>
  )
}
