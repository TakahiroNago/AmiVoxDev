import { useCallback, useEffect, useRef, useState } from 'react'

/** Longest recording accepted before it is stopped automatically. */
export const MAX_RECORDING_MS = 60_000

/** Containers AmiVoice accepts with a header, in order of preference. */
const PREFERRED_MIME_TYPES = ['audio/webm;codecs=opus', 'audio/webm', 'audio/ogg;codecs=opus', 'audio/ogg']

/** An error whose message is Japanese text that is safe to show to the user. */
export class RecorderError extends Error {
  constructor(message: string) {
    super(message)
    this.name = 'RecorderError'
  }
}

export function isRecordingSupported(): boolean {
  return (
    typeof navigator !== 'undefined' &&
    typeof navigator.mediaDevices?.getUserMedia === 'function' &&
    typeof MediaRecorder !== 'undefined'
  )
}

function pickMimeType(): string | undefined {
  if (typeof MediaRecorder.isTypeSupported !== 'function') return undefined
  return PREFERRED_MIME_TYPES.find((t) => MediaRecorder.isTypeSupported(t))
}

function toRecorderError(err: unknown): RecorderError {
  const name = err instanceof DOMException || err instanceof Error ? err.name : ''
  switch (name) {
    case 'NotAllowedError':
    case 'SecurityError':
      return new RecorderError(
        'マイクの使用が許可されていません。ブラウザのアドレスバーからマイクへのアクセスを許可してください。',
      )
    case 'NotFoundError':
    case 'OverconstrainedError':
      return new RecorderError('マイクが見つかりません。マイクが接続されているか確認してください。')
    case 'NotReadableError':
    case 'AbortError':
      return new RecorderError('マイクを使用できません。他のアプリがマイクを使用していないか確認してください。')
    default:
      return new RecorderError('録音を開始できませんでした。もう一度お試しください。')
  }
}

interface Session {
  recorder: MediaRecorder
  stream: MediaStream
  chunks: Blob[]
  audioContext: AudioContext | null
  rafId: number | null
  timerId: ReturnType<typeof setTimeout> | null
  tickId: ReturnType<typeof setInterval> | null
}

export interface Recorder {
  /** Input level from 0 to 1 while recording. */
  level: number
  /** Milliseconds since the recording started. */
  elapsedMs: number
  start: () => Promise<void>
  /** Stops and returns the recorded audio. The audio only ever lives in memory. */
  stop: () => Promise<Blob>
  /** Stops and discards the recording. */
  cancel: () => void
}

/**
 * Records microphone audio with MediaRecorder.
 * `onMaxDuration` fires when the recording reaches MAX_RECORDING_MS; the
 * caller is expected to call `stop()`.
 */
export function useRecorder(onMaxDuration?: () => void): Recorder {
  const [level, setLevel] = useState(0)
  const [elapsedMs, setElapsedMs] = useState(0)
  const sessionRef = useRef<Session | null>(null)
  const onMaxRef = useRef(onMaxDuration)
  onMaxRef.current = onMaxDuration

  const release = useCallback((s: Session) => {
    if (s.rafId !== null) cancelAnimationFrame(s.rafId)
    if (s.timerId !== null) clearTimeout(s.timerId)
    if (s.tickId !== null) clearInterval(s.tickId)
    s.stream.getTracks().forEach((t) => t.stop())
    void s.audioContext?.close().catch(() => undefined)
    s.chunks.length = 0
    if (sessionRef.current === s) sessionRef.current = null
    setLevel(0)
    setElapsedMs(0)
  }, [])

  const start = useCallback(async () => {
    if (sessionRef.current) return
    if (!isRecordingSupported()) {
      throw new RecorderError(
        'このブラウザは音声録音に対応していません。最新の Chrome、Edge、Firefox をお使いください。',
      )
    }

    let stream: MediaStream
    try {
      stream = await navigator.mediaDevices.getUserMedia({
        audio: { channelCount: 1, echoCancellation: true, noiseSuppression: true },
      })
    } catch (err) {
      throw toRecorderError(err)
    }

    let recorder: MediaRecorder
    try {
      const mimeType = pickMimeType()
      recorder = new MediaRecorder(stream, mimeType ? { mimeType } : undefined)
    } catch (err) {
      stream.getTracks().forEach((t) => t.stop())
      throw toRecorderError(err)
    }

    const session: Session = {
      recorder,
      stream,
      chunks: [],
      audioContext: null,
      rafId: null,
      timerId: null,
      tickId: null,
    }
    recorder.ondataavailable = (ev) => {
      if (ev.data.size > 0) session.chunks.push(ev.data)
    }

    // Level meter. It is a visual aid only, so any failure here is ignored.
    try {
      if (typeof AudioContext !== 'undefined') {
        const ctx = new AudioContext()
        const analyser = ctx.createAnalyser()
        analyser.fftSize = 512
        ctx.createMediaStreamSource(stream).connect(analyser)
        const data = new Uint8Array(analyser.fftSize)
        const tick = () => {
          analyser.getByteTimeDomainData(data)
          let sum = 0
          for (const v of data) {
            const x = (v - 128) / 128
            sum += x * x
          }
          setLevel(Math.min(1, Math.sqrt(sum / data.length) * 4))
          session.rafId = requestAnimationFrame(tick)
        }
        session.audioContext = ctx
        session.rafId = requestAnimationFrame(tick)
      }
    } catch {
      session.audioContext = null
    }

    const startedAt = Date.now()
    session.tickId = setInterval(() => setElapsedMs(Date.now() - startedAt), 200)
    session.timerId = setTimeout(() => onMaxRef.current?.(), MAX_RECORDING_MS)

    sessionRef.current = session
    recorder.start()
  }, [])

  const stop = useCallback((): Promise<Blob> => {
    const session = sessionRef.current
    if (!session) {
      return Promise.reject(new RecorderError('録音が開始されていません。'))
    }
    return new Promise<Blob>((resolve, reject) => {
      const { recorder } = session
      recorder.onstop = () => {
        const blob = new Blob(session.chunks, { type: recorder.mimeType || 'audio/webm' })
        release(session)
        resolve(blob)
      }
      recorder.onerror = () => {
        release(session)
        reject(new RecorderError('録音中にエラーが発生しました。もう一度お試しください。'))
      }
      try {
        recorder.stop()
      } catch {
        release(session)
        reject(new RecorderError('録音を停止できませんでした。もう一度お試しください。'))
      }
    })
  }, [release])

  const cancel = useCallback(() => {
    const session = sessionRef.current
    if (!session) return
    const { recorder } = session
    recorder.ondataavailable = null
    recorder.onstop = null
    recorder.onerror = null
    try {
      if (recorder.state !== 'inactive') recorder.stop()
    } catch {
      // Already stopped.
    }
    release(session)
  }, [release])

  // Release the microphone if the component unmounts mid-recording.
  useEffect(() => cancel, [cancel])

  return { level, elapsedMs, start, stop, cancel }
}
