import { vi } from 'vitest'

export interface FakeMedia {
  getUserMedia: ReturnType<typeof vi.fn>
  /** Stop functions of every microphone track handed out. */
  trackStops: ReturnType<typeof vi.fn>[]
  recorders: FakeMediaRecorder[]
}

export class FakeMediaRecorder {
  static isTypeSupported = (type: string) => type.startsWith('audio/webm')
  static instances: FakeMediaRecorder[] = []
  /** Bytes produced by the next recording. Empty string simulates silence with no data. */
  static nextData = 'fake-opus-audio'

  state: 'inactive' | 'recording' = 'inactive'
  mimeType: string
  ondataavailable: ((ev: { data: Blob }) => void) | null = null
  onstop: (() => void) | null = null
  onerror: (() => void) | null = null

  constructor(_stream: unknown, options?: { mimeType?: string }) {
    this.mimeType = options?.mimeType ?? 'audio/webm'
    FakeMediaRecorder.instances.push(this)
  }

  start() {
    this.state = 'recording'
  }

  stop() {
    this.state = 'inactive'
    this.ondataavailable?.({ data: new Blob([FakeMediaRecorder.nextData], { type: this.mimeType }) })
    this.onstop?.()
  }
}

/** Replaces the browser recording APIs so tests never touch a real microphone. */
export function installFakeMedia(options: { getUserMediaError?: Error } = {}): FakeMedia {
  FakeMediaRecorder.instances = []
  FakeMediaRecorder.nextData = 'fake-opus-audio'
  const trackStops: ReturnType<typeof vi.fn>[] = []

  const getUserMedia = vi.fn(async () => {
    if (options.getUserMediaError) throw options.getUserMediaError
    const stop = vi.fn()
    trackStops.push(stop)
    return { getTracks: () => [{ stop }] }
  })

  vi.stubGlobal('MediaRecorder', FakeMediaRecorder)
  Object.defineProperty(navigator, 'mediaDevices', {
    configurable: true,
    value: { getUserMedia },
  })

  return { getUserMedia, trackStops, recorders: FakeMediaRecorder.instances }
}

export function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  })
}

export function errorResponse(status: number, code: string, message: string): Response {
  return jsonResponse({ error: { code, message } }, status)
}

type RouteHandler = (init: RequestInit | undefined, url: string) => Response | Promise<Response>

/**
 * Stubs global fetch with a router keyed by "METHOD path". The key matches
 * when the request path starts with it. Unknown requests fail the test loudly.
 */
export function mockFetch(routes: Record<string, RouteHandler>) {
  const fn = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = typeof input === 'string' ? input : input.toString()
    const method = (init?.method ?? 'GET').toUpperCase()
    const key = Object.keys(routes).find((k) => {
      const [m, path] = k.split(' ')
      return m === method && url.startsWith(path)
    })
    if (!key) throw new Error(`unexpected request: ${method} ${url}`)

    const signal = init?.signal
    if (signal?.aborted) throw new DOMException('aborted', 'AbortError')
    const result = Promise.resolve(routes[key](init, url))
    if (!signal) return result
    return await Promise.race([
      result,
      new Promise<never>((_, reject) =>
        signal.addEventListener('abort', () => reject(new DOMException('aborted', 'AbortError'))),
      ),
    ])
  })
  vi.stubGlobal('fetch', fn)
  return fn
}

/** Builds a chat stream response from agent events. */
export function sseResponse(events: object[]): Response {
  const body = events.map((e) => `data: ${JSON.stringify(e)}\n\n`).join('')
  return new Response(body, { status: 200, headers: { 'Content-Type': 'text/event-stream' } })
}

/** A chat stream the test feeds event by event. */
export function controlledSse() {
  const encoder = new TextEncoder()
  let controller!: ReadableStreamDefaultController<Uint8Array>
  const stream = new ReadableStream<Uint8Array>({
    start(c) {
      controller = c
    },
  })
  return {
    response: new Response(stream, { status: 200, headers: { 'Content-Type': 'text/event-stream' } }),
    push: (event: object) => controller.enqueue(encoder.encode(`data: ${JSON.stringify(event)}\n\n`)),
    close: () => controller.close(),
  }
}

export function requestJson(init: RequestInit | undefined): Record<string, unknown> {
  return JSON.parse(String(init?.body ?? '{}')) as Record<string, unknown>
}

export function deferred<T>() {
  let resolve!: (value: T) => void
  let reject!: (reason: unknown) => void
  const promise = new Promise<T>((res, rej) => {
    resolve = res
    reject = rej
  })
  return { promise, resolve, reject }
}

export const STATUS_OK = {
  amivoice: { configured: true, detail: '-a-general' },
  openai: { configured: true, detail: 'test-model' },
  github: { configured: true },
}
