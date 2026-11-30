import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it, vi } from 'vitest'
import App from './App'
import {
  STATUS_OK,
  deferred,
  errorResponse,
  installFakeMedia,
  jsonResponse,
  mockFetch,
  sseResponse,
} from './test/fakeMedia'

const START = '音声入力を開始'
const STOP = '録音を停止して認識する'

function transcript(text: string) {
  return jsonResponse({ text, confidence: 0.91, elapsed_ms: 1234, audio_bytes: 15 })
}

function calls(fetchMock: ReturnType<typeof mockFetch>, path: string) {
  return fetchMock.mock.calls.filter(([url]) => String(url).startsWith(path))
}

describe('connection status', () => {
  it('shows the app name and the status of each service', async () => {
    mockFetch({
      'GET /api/status': () =>
        jsonResponse({ ...STATUS_OK, openai: { configured: false, detail: 'test-model' } }),
    })
    render(<App />)

    expect(screen.getByRole('heading', { name: 'AmiVoxDev' })).toBeInTheDocument()
    await waitFor(() => expect(screen.getByTestId('status-amivoice')).toHaveTextContent('設定済み'))
    expect(screen.getByTestId('status-openai')).toHaveTextContent('未設定')
    expect(screen.getByTestId('status-github')).toHaveTextContent('設定済み')
  })

  it('shows a Japanese error when the backend is unreachable', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn(async () => {
        throw new TypeError('Failed to fetch')
      }),
    )
    render(<App />)

    expect(await screen.findByRole('alert')).toHaveTextContent('サーバーに接続できませんでした')
    expect(screen.getByTestId('status-amivoice')).toHaveTextContent('確認不可')
  })

  it('shows the server error message and recovers on refresh', async () => {
    let first = true
    mockFetch({
      'GET /api/status': () => {
        if (first) {
          first = false
          return errorResponse(500, 'internal_error', 'サーバー内部でエラーが発生しました。')
        }
        return jsonResponse(STATUS_OK)
      },
    })
    render(<App />)

    expect(await screen.findByRole('alert')).toHaveTextContent('サーバー内部でエラーが発生しました。')

    await userEvent.click(screen.getByRole('button', { name: '再確認' }))
    await waitFor(() => expect(screen.queryByRole('alert')).not.toBeInTheDocument())
    expect(screen.getByTestId('status-amivoice')).toHaveTextContent('設定済み')
  })
})

describe('voice input', () => {
  it('moves through idle → recording → transcribing → idle and shows the recognized text', async () => {
    const user = userEvent.setup()
    const media = installFakeMedia()
    const pending = deferred<Response>()
    const fetchMock = mockFetch({
      'GET /api/status': () => jsonResponse(STATUS_OK),
      'POST /api/transcribe': () => pending.promise,
    })
    render(<App />)

    expect(screen.getByTestId('voice-state')).toHaveTextContent('待機中')

    await user.click(screen.getByRole('button', { name: START }))
    expect(screen.getByTestId('voice-state')).toHaveTextContent('録音中')
    expect(screen.getByTestId('level-meter')).toBeInTheDocument()
    expect(media.getUserMedia).toHaveBeenCalledTimes(1)

    await user.click(screen.getByRole('button', { name: STOP }))
    await waitFor(() => expect(screen.getByTestId('voice-state')).toHaveTextContent('音声を認識中'))
    expect(screen.getByRole('button', { name: '送信' })).toBeDisabled()

    pending.resolve(transcript('Tauriでgood first issueを探して'))
    await waitFor(() => expect(screen.getByRole('textbox')).toHaveValue('Tauriでgood first issueを探して'))
    expect(screen.getByTestId('voice-state')).toHaveTextContent('待機中')
    expect(screen.getByTestId('draft-meta')).toHaveTextContent('信頼度 91%')
    expect(screen.getByTestId('draft-meta')).toHaveTextContent('1.2秒')

    // The audio went to the backend with a bare media type, and the microphone was released.
    const [call] = calls(fetchMock, '/api/transcribe')
    expect(call[1]?.method).toBe('POST')
    expect(call[1]?.headers).toEqual({ 'Content-Type': 'audio/webm' })
    expect(call[1]?.body).toBeInstanceOf(Blob)
    expect(media.trackStops[0]).toHaveBeenCalled()

    // Nothing is sent onward until the user submits.
    expect(screen.queryByTestId('message-user')).not.toBeInTheDocument()
    expect(within(screen.getByLabelText('操作履歴')).getByText(/音声認識: Tauri/)).toBeInTheDocument()
  })

  it('lets the user edit the recognized text before sending it', async () => {
    const user = userEvent.setup()
    installFakeMedia()
    mockFetch({
      'GET /api/status': () => jsonResponse(STATUS_OK),
      'POST /api/transcribe': () => transcript('タウリでgood first issueを探して'),
      'POST /api/chat': () => sseResponse([{ type: 'done' }]),
    })
    render(<App />)

    await user.click(screen.getByRole('button', { name: START }))
    await user.click(screen.getByRole('button', { name: STOP }))
    const box = await screen.findByDisplayValue('タウリでgood first issueを探して')

    await user.clear(box)
    await user.type(box, 'Tauriでgood first issueを探して')
    await user.click(screen.getByRole('button', { name: '送信' }))

    const message = screen.getByTestId('message-user')
    expect(message).toHaveTextContent('Tauriでgood first issueを探して')
    expect(message).toHaveTextContent('音声入力')
    expect(screen.getByRole('textbox')).toHaveValue('')
  })

  it('loads a sent message back into the draft for editing and resending', async () => {
    const user = userEvent.setup()
    installFakeMedia()
    mockFetch({
      'GET /api/status': () => jsonResponse(STATUS_OK),
      'POST /api/chat': () => sseResponse([{ type: 'done' }]),
    })
    render(<App />)

    await user.type(screen.getByRole('textbox'), 'Rustのissueを探して')
    await user.click(screen.getByRole('button', { name: '送信' }))
    expect(screen.getByTestId('message-user')).toHaveTextContent('テキスト入力')

    await waitFor(() => expect(screen.getByTestId('voice-state')).toHaveTextContent('完了'))
    await user.click(screen.getByRole('button', { name: '編集' }))
    const box = screen.getByRole('textbox')
    expect(box).toHaveValue('Rustのissueを探して')

    await user.type(box, '。securityラベル付きで')
    await user.click(screen.getByRole('button', { name: '送信' }))
    await waitFor(() => expect(screen.getAllByTestId('message-user')).toHaveLength(2))
    const sent = screen.getAllByTestId('message-user')
    await waitFor(() => expect(screen.getAllByTestId('message-user')).toHaveLength(2))
    expect(sent[1]).toHaveTextContent('Rustのissueを探して。securityラベル付きで')
  })

  it('cancels a recording without sending any audio', async () => {
    const user = userEvent.setup()
    const media = installFakeMedia()
    const fetchMock = mockFetch({ 'GET /api/status': () => jsonResponse(STATUS_OK) })
    render(<App />)

    await user.click(screen.getByRole('button', { name: START }))
    expect(screen.getByTestId('voice-state')).toHaveTextContent('録音中')

    await user.click(screen.getByRole('button', { name: 'キャンセル' }))
    expect(screen.getByTestId('voice-state')).toHaveTextContent('待機中')
    expect(calls(fetchMock, '/api/transcribe')).toHaveLength(0)
    expect(media.trackStops[0]).toHaveBeenCalled()
    expect(screen.getByRole('textbox')).toHaveValue('')
    expect(screen.queryByRole('button', { name: 'キャンセル' })).not.toBeInTheDocument()
  })

  it('cancels recognition in progress and ignores the late result', async () => {
    const user = userEvent.setup()
    installFakeMedia()
    const pending = deferred<Response>()
    mockFetch({
      'GET /api/status': () => jsonResponse(STATUS_OK),
      'POST /api/transcribe': () => pending.promise,
    })
    render(<App />)

    await user.click(screen.getByRole('button', { name: START }))
    await user.click(screen.getByRole('button', { name: STOP }))
    await waitFor(() => expect(screen.getByTestId('voice-state')).toHaveTextContent('音声を認識中'))

    await user.click(screen.getByRole('button', { name: 'キャンセル' }))
    expect(screen.getByTestId('voice-state')).toHaveTextContent('待機中')

    pending.resolve(transcript('遅れて届いた結果'))
    await new Promise((r) => setTimeout(r, 20))
    expect(screen.getByRole('textbox')).toHaveValue('')
    expect(screen.queryByTestId('voice-error')).not.toBeInTheDocument()
  })

  it('shows the recognition error in Japanese and allows another attempt', async () => {
    const user = userEvent.setup()
    installFakeMedia()
    let attempt = 0
    mockFetch({
      'GET /api/status': () => jsonResponse(STATUS_OK),
      'POST /api/transcribe': () => {
        attempt += 1
        return attempt === 1
          ? errorResponse(422, 'no_speech', '音声を聞き取れませんでした。マイクに近づいて、はっきりと話してみてください。')
          : transcript('もう一度話しました')
      },
    })
    render(<App />)

    await user.click(screen.getByRole('button', { name: START }))
    await user.click(screen.getByRole('button', { name: STOP }))

    expect(await screen.findByTestId('voice-error')).toHaveTextContent('音声を聞き取れませんでした')
    expect(screen.getByTestId('voice-state')).toHaveTextContent('エラー')
    expect(within(screen.getByLabelText('操作履歴')).getByText('音声認識に失敗')).toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: START }))
    expect(screen.queryByTestId('voice-error')).not.toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: STOP }))
    expect(await screen.findByDisplayValue('もう一度話しました')).toBeInTheDocument()
  })

  it('explains how to fix a denied microphone permission', async () => {
    const user = userEvent.setup()
    installFakeMedia({ getUserMediaError: new DOMException('denied', 'NotAllowedError') })
    const fetchMock = mockFetch({ 'GET /api/status': () => jsonResponse(STATUS_OK) })
    render(<App />)

    await user.click(screen.getByRole('button', { name: START }))

    expect(await screen.findByTestId('voice-error')).toHaveTextContent('マイクの使用が許可されていません')
    expect(calls(fetchMock, '/api/transcribe')).toHaveLength(0)

    await user.click(screen.getByRole('button', { name: '閉じる' }))
    expect(screen.queryByTestId('voice-error')).not.toBeInTheDocument()
    expect(screen.getByTestId('voice-state')).toHaveTextContent('待機中')
  })

  it('reports an empty recording instead of calling the API', async () => {
    const user = userEvent.setup()
    installFakeMedia()
    const { FakeMediaRecorder } = await import('./test/fakeMedia')
    FakeMediaRecorder.nextData = ''
    const fetchMock = mockFetch({ 'GET /api/status': () => jsonResponse(STATUS_OK) })
    render(<App />)

    await user.click(screen.getByRole('button', { name: START }))
    await user.click(screen.getByRole('button', { name: STOP }))

    expect(await screen.findByTestId('voice-error')).toHaveTextContent('音声が録音されませんでした')
    expect(calls(fetchMock, '/api/transcribe')).toHaveLength(0)
  })
})
