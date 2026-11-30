import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it } from 'vitest'
import App from './App'
import type { Issue, PendingAction } from './api/client'
import {
  STATUS_OK,
  controlledSse,
  errorResponse,
  installFakeMedia,
  jsonResponse,
  mockFetch,
  requestJson,
  sseResponse,
} from './test/fakeMedia'

const START = '音声入力を開始'
const STOP = '録音を停止して認識する'

const ISSUE_A: Issue = {
  repo: 'tauri-apps/tauri',
  number: 16434,
  title: 'macOS title bar height changes',
  state: 'open',
  url: 'https://github.com/tauri-apps/tauri/issues/16434',
  labels: ['help wanted'],
  author: 'alice',
  comments: 5,
  created_at: '2026-10-01T00:00:00Z',
  updated_at: '2026-11-20T00:00:00Z',
}
const ISSUE_B: Issue = { ...ISSUE_A, number: 14154, title: 'Async command re-invoked on reload' }

const SEARCH_STREAM = [
  { type: 'session', session_id: 'sess-1' },
  { type: 'tool_start', tool: 'search_github_issues', label: 'Issue検索' },
  {
    type: 'tool_result',
    tool: 'search_github_issues',
    ok: true,
    label: 'Issue検索: is:issue repo:tauri-apps/tauri（18件）',
    issues: [ISSUE_A, ISSUE_B],
  },
  {
    type: 'tool_result',
    tool: 'attach_issue_summaries',
    ok: true,
    label: '要約の付与',
    summaries: [{ repo: 'tauri-apps/tauri', number: 16434, summary: 'フルスクリーン切替でタイトルバーが崩れる' }],
  },
  { type: 'text_delta', delta: 'help wanted のIssueが' },
  { type: 'text_delta', delta: '2件見つかりました。' },
  { type: 'done' },
]

const ISSUE_ACTION: PendingAction = {
  id: 'a1b2c3d4e5f60718293a4b5c6d7e8f90',
  kind: 'create_issue',
  repo: 'me/oss-notes',
  title: 'Tauri #16434 を調査する',
  body: '元Issue: tauri-apps/tauri#16434',
  expires_at: '2026-11-30T10:10:00Z',
}

const PROPOSAL_STREAM = [
  { type: 'session', session_id: 'sess-1' },
  { type: 'tool_start', tool: 'create_issue', label: 'Issue作成の提案' },
  { type: 'tool_result', tool: 'create_issue', ok: true, label: 'Issue作成の提案: me/oss-notes', action: ISSUE_ACTION },
  { type: 'text_delta', delta: '確認画面で内容を確かめて、実行ボタンを押してください。' },
  { type: 'done' },
]

function calls(fetchMock: ReturnType<typeof mockFetch>, path: string) {
  return fetchMock.mock.calls.filter(([url]) => String(url).startsWith(path))
}

async function sendText(user: ReturnType<typeof userEvent.setup>, text: string) {
  await user.type(screen.getByPlaceholderText('マイクで話すか、ここに入力してください'), text)
  await user.click(screen.getByRole('button', { name: '送信' }))
}

beforeEach(() => {
  localStorage.clear()
  installFakeMedia()
})

describe('chat', () => {
  it('sends the edited transcript and renders the streamed search results', async () => {
    const user = userEvent.setup()
    const fetchMock = mockFetch({
      'GET /api/status': () => jsonResponse(STATUS_OK),
      'POST /api/transcribe': () =>
        jsonResponse({ text: 'タウリでヘルプウォンテッドを探して', confidence: 0.8, elapsed_ms: 900, audio_bytes: 15 }),
      'POST /api/chat': () => sseResponse(SEARCH_STREAM),
    })
    render(<App />)

    await user.click(screen.getByRole('button', { name: START }))
    await user.click(screen.getByRole('button', { name: STOP }))
    const box = await screen.findByDisplayValue('タウリでヘルプウォンテッドを探して')
    // Recognition alone does not contact the AI.
    expect(calls(fetchMock, '/api/chat')).toHaveLength(0)

    await user.clear(box)
    await user.type(box, 'Tauriでhelp wantedを探して')
    await user.click(screen.getByRole('button', { name: '送信' }))

    const cards = await screen.findAllByTestId('issue-card')
    expect(cards).toHaveLength(2)
    expect(cards[0]).toHaveTextContent('tauri-apps/tauri#16434')
    expect(within(cards[0]).getByTestId('issue-summary')).toHaveTextContent('フルスクリーン切替でタイトルバーが崩れる')
    expect(within(cards[1]).queryByTestId('issue-summary')).not.toBeInTheDocument()

    expect(screen.getByTestId('ai-answer')).toHaveTextContent('help wanted のIssueが2件見つかりました。')
    await waitFor(() => expect(screen.getByTestId('voice-state')).toHaveTextContent('完了'))
    expect(screen.queryByTestId('ai-activity')).not.toBeInTheDocument()

    const [chatCall] = calls(fetchMock, '/api/chat')
    expect(requestJson(chatCall[1])).toEqual({ session_id: '', message: 'Tauriでhelp wantedを探して' })
    expect(chatCall[1]?.headers).toEqual({ 'Content-Type': 'application/json' })

    const history = within(screen.getByLabelText('操作履歴'))
    expect(history.getByText(/Issue検索: is:issue repo:tauri-apps\/tauri（18件）/)).toBeInTheDocument()
    expect(history.getByText(/音声認識:/)).toBeInTheDocument()
    expect(history.queryByText('要約の付与')).not.toBeInTheDocument()
  })

  it('keeps the session across messages and sends follow-ups from a card', async () => {
    const user = userEvent.setup()
    const fetchMock = mockFetch({
      'GET /api/status': () => jsonResponse(STATUS_OK),
      'POST /api/chat': () => sseResponse(SEARCH_STREAM),
    })
    render(<App />)

    await sendText(user, 'Tauriのissue')
    await screen.findAllByTestId('issue-card')
    await waitFor(() => expect(screen.getByTestId('voice-state')).toHaveTextContent('完了'))

    await user.click(screen.getAllByRole('button', { name: '分析して' })[0])
    await waitFor(() => expect(calls(fetchMock, '/api/chat')).toHaveLength(2))
    expect(requestJson(calls(fetchMock, '/api/chat')[1][1])).toEqual({
      session_id: 'sess-1',
      message: 'tauri-apps/tauri#16434 の難易度と実装方針を分析して',
    })
  })

  it('shows what the agent is doing while the answer streams', async () => {
    const user = userEvent.setup()
    const stream = controlledSse()
    mockFetch({
      'GET /api/status': () => jsonResponse(STATUS_OK),
      'POST /api/chat': () => stream.response,
    })
    render(<App />)

    await sendText(user, '探して')
    expect(await screen.findByTestId('ai-activity')).toHaveTextContent('考えています…')
    expect(screen.getByTestId('voice-state')).toHaveTextContent('AIが処理中')
    expect(screen.getByRole('button', { name: '送信' })).toBeDisabled()

    stream.push({ type: 'tool_start', tool: 'search_github_issues', label: 'Issue検索' })
    await waitFor(() => expect(screen.getByTestId('ai-activity')).toHaveTextContent('Issue検索…'))

    stream.push({ type: 'text_delta', delta: '途中の' })
    await waitFor(() => expect(screen.getByTestId('ai-answer')).toHaveTextContent('途中の'))
    stream.push({ type: 'text_delta', delta: '回答' })
    stream.push({ type: 'done' })
    stream.close()

    await waitFor(() => expect(screen.getByTestId('voice-state')).toHaveTextContent('完了'))
    expect(screen.getByTestId('ai-answer')).toHaveTextContent('途中の回答')
  })

  it('sends automatically after recognition when auto-send is on', async () => {
    const user = userEvent.setup()
    const fetchMock = mockFetch({
      'GET /api/status': () => jsonResponse(STATUS_OK),
      'POST /api/transcribe': () =>
        jsonResponse({ text: 'Rustのissueを探して', confidence: 0.9, elapsed_ms: 800, audio_bytes: 15 }),
      'POST /api/chat': () => sseResponse([{ type: 'text_delta', delta: 'はい。' }, { type: 'done' }]),
    })
    render(<App />)

    await user.click(screen.getByRole('checkbox', { name: /自動で送信/ }))
    await user.click(screen.getByRole('button', { name: START }))
    await user.click(screen.getByRole('button', { name: STOP }))

    expect(await screen.findByTestId('ai-answer')).toHaveTextContent('はい。')
    expect(requestJson(calls(fetchMock, '/api/chat')[0][1]).message).toBe('Rustのissueを探して')
    expect(screen.getByTestId('message-user')).toHaveTextContent('音声入力')
    expect(screen.getByRole('textbox')).toHaveValue('')
    expect(localStorage.getItem('amivoxdev.autoSend')).toBe('1')
  })

  it('shows an error event from the agent in Japanese', async () => {
    const user = userEvent.setup()
    mockFetch({
      'GET /api/status': () => jsonResponse(STATUS_OK),
      'POST /api/chat': () =>
        sseResponse([
          { type: 'text_delta', delta: '途中まで' },
          { type: 'error', message: 'OpenAI APIの利用制限に達しました。少し待ってからもう一度お試しください。' },
          { type: 'done' },
        ]),
    })
    render(<App />)

    await sendText(user, '探して')
    expect(await screen.findByTestId('ai-error')).toHaveTextContent('OpenAI APIの利用制限に達しました')
    expect(screen.getByTestId('voice-state')).toHaveTextContent('エラー')
    expect(screen.getByTestId('ai-answer')).toHaveTextContent('途中まで')
    expect(within(screen.getByLabelText('操作履歴')).getByText('AIの処理に失敗')).toBeInTheDocument()
  })

  it('shows the reason when the chat request is refused', async () => {
    const user = userEvent.setup()
    mockFetch({
      'GET /api/status': () => jsonResponse(STATUS_OK),
      'POST /api/chat': () =>
        errorResponse(503, 'openai_not_configured', 'OpenAI APIキーが設定されていません。.env の OPENAI_API_KEY を設定してください。'),
    })
    render(<App />)

    await sendText(user, '探して')
    expect(await screen.findByTestId('ai-error')).toHaveTextContent('OpenAI APIキーが設定されていません')
    expect(screen.getByTestId('voice-error')).toHaveTextContent('OPENAI_API_KEY')
  })

  it('cancels processing and ignores events that arrive afterwards', async () => {
    const user = userEvent.setup()
    const stream = controlledSse()
    mockFetch({
      'GET /api/status': () => jsonResponse(STATUS_OK),
      'POST /api/chat': () => stream.response,
    })
    render(<App />)

    await sendText(user, '探して')
    await screen.findByTestId('ai-activity')
    await user.click(screen.getByRole('button', { name: 'キャンセル' }))

    expect(screen.getByTestId('voice-state')).toHaveTextContent('待機中')
    await waitFor(() => expect(screen.queryByTestId('ai-activity')).not.toBeInTheDocument())
    expect(screen.queryByTestId('ai-answer')).not.toBeInTheDocument()
    expect(screen.queryByTestId('voice-error')).not.toBeInTheDocument()
  })

  it('shows text from the AI as plain text, never as markup', async () => {
    const user = userEvent.setup()
    mockFetch({
      'GET /api/status': () => jsonResponse(STATUS_OK),
      'POST /api/chat': () =>
        sseResponse([
          { type: 'text_delta', delta: '<img src=x onerror="alert(1)"> [click](javascript:alert(2))' },
          { type: 'done' },
        ]),
    })
    const { container } = render(<App />)

    await sendText(user, '見せて')
    const answer = await screen.findByTestId('ai-answer')
    expect(answer).toHaveTextContent('<img src=x onerror="alert(1)">')
    expect(container.querySelector('img')).toBeNull()
    expect(within(answer).queryByRole('link')).not.toBeInTheDocument()
  })

  it('starts a new conversation with a fresh session', async () => {
    const user = userEvent.setup()
    const fetchMock = mockFetch({
      'GET /api/status': () => jsonResponse(STATUS_OK),
      'POST /api/chat': () => sseResponse(SEARCH_STREAM),
    })
    render(<App />)

    await sendText(user, '探して')
    await screen.findAllByTestId('issue-card')
    await waitFor(() => expect(screen.getByTestId('voice-state')).toHaveTextContent('完了'))

    await user.click(screen.getByRole('button', { name: '新しい会話' }))
    expect(screen.queryByTestId('issue-card')).not.toBeInTheDocument()
    expect(screen.getByTestId('voice-state')).toHaveTextContent('待機中')

    await sendText(user, 'もう一度')
    await waitFor(() => expect(calls(fetchMock, '/api/chat')).toHaveLength(2))
    expect(requestJson(calls(fetchMock, '/api/chat')[1][1]).session_id).toBe('')
  })

  it('opens the issue detail panel from a card', async () => {
    const user = userEvent.setup()
    mockFetch({
      'GET /api/status': () => jsonResponse(STATUS_OK),
      'POST /api/chat': () => sseResponse(SEARCH_STREAM),
      'GET /api/github/repos/': () =>
        jsonResponse({ ...ISSUE_A, body: 'Steps to reproduce', body_truncated: false, comment_list: [] }),
    })
    render(<App />)

    await sendText(user, '探して')
    const cards = await screen.findAllByTestId('issue-card')
    await user.click(within(cards[0]).getByRole('button', { name: '詳細を見る' }))

    const dialog = await screen.findByRole('dialog', { name: 'Issue詳細' })
    expect(await within(dialog).findByTestId('issue-body')).toHaveTextContent('Steps to reproduce')
  })
})

describe('write confirmation', () => {
  function setup(extra: Parameters<typeof mockFetch>[0] = {}) {
    return mockFetch({
      'GET /api/status': () => jsonResponse(STATUS_OK),
      'POST /api/chat': () => sseResponse(PROPOSAL_STREAM),
      ...extra,
    })
  }

  it('shows what will be written and writes nothing until the user approves', async () => {
    const user = userEvent.setup()
    const fetchMock = setup({
      'POST /api/actions/': () =>
        jsonResponse({ kind: 'create_issue', repo: 'me/oss-notes', number: 12, url: 'https://github.com/me/oss-notes/issues/12' }),
    })
    render(<App />)

    await sendText(user, 'このIssueを me/oss-notes に登録して')

    const dialog = await screen.findByRole('alertdialog')
    expect(within(dialog).getByTestId('confirm-operation')).toHaveTextContent('Issueの作成')
    expect(within(dialog).getByTestId('confirm-repo')).toHaveTextContent('me/oss-notes')
    expect(within(dialog).getByTestId('confirm-issue')).toHaveTextContent('新規作成')
    expect(within(dialog).getByLabelText('タイトル')).toHaveValue('Tauri #16434 を調査する')
    expect(within(dialog).getByLabelText(/本文/)).toHaveValue('元Issue: tauri-apps/tauri#16434')
    expect(within(dialog).getByRole('button', { name: '実行する' })).toBeInTheDocument()
    expect(within(dialog).getByRole('button', { name: 'キャンセル' })).toHaveFocus()

    // While waiting, nothing has been written and voice input is locked.
    await waitFor(() => expect(screen.getByTestId('voice-state')).toHaveTextContent('確認待ち'))
    expect(calls(fetchMock, '/api/actions')).toHaveLength(0)
    expect(screen.getByRole('button', { name: START })).toBeDisabled()
    expect(screen.getByRole('button', { name: '送信' })).toBeDisabled()

    await user.click(within(dialog).getByRole('button', { name: '実行する' }))

    const notice = await screen.findByTestId('message-notice')
    expect(notice).toHaveTextContent('Issueを作成しました: me/oss-notes#12')
    expect(within(notice).getByRole('link')).toHaveAttribute('href', 'https://github.com/me/oss-notes/issues/12')
    expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
    expect(screen.getByTestId('voice-state')).toHaveTextContent('完了')

    const [confirm] = calls(fetchMock, '/api/actions')
    expect(confirm[0]).toBe(`/api/actions/${ISSUE_ACTION.id}/confirm`)
    expect(requestJson(confirm[1])).toEqual({
      confirm: true,
      title: 'Tauri #16434 を調査する',
      body: '元Issue: tauri-apps/tauri#16434',
    })
    expect(within(screen.getByLabelText('操作履歴')).getByText('Issue作成: me/oss-notes#12')).toBeInTheDocument()
  })

  it('sends the user’s edits from the dialog', async () => {
    const user = userEvent.setup()
    const fetchMock = setup({
      'POST /api/actions/': () =>
        jsonResponse({ kind: 'create_issue', repo: 'me/oss-notes', number: 13, url: 'https://github.com/me/oss-notes/issues/13' }),
    })
    render(<App />)

    await sendText(user, '登録して')
    const dialog = await screen.findByRole('alertdialog')
    const title = within(dialog).getByLabelText('タイトル')
    await user.clear(title)
    expect(within(dialog).getByRole('button', { name: '実行する' })).toBeDisabled()
    await user.type(title, '修正したタイトル')
    await user.click(within(dialog).getByRole('button', { name: '実行する' }))

    await screen.findByTestId('message-notice')
    expect(requestJson(calls(fetchMock, '/api/actions')[0][1]).title).toBe('修正したタイトル')
  })

  it('cancels without writing', async () => {
    const user = userEvent.setup()
    const fetchMock = setup({ 'POST /api/actions/': () => new Response(null, { status: 204 }) })
    render(<App />)

    await sendText(user, '登録して')
    const dialog = await screen.findByRole('alertdialog')
    await user.click(within(dialog).getByRole('button', { name: 'キャンセル' }))

    expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
    expect(await screen.findByTestId('message-notice')).toHaveTextContent('キャンセルしました')
    expect(screen.getByTestId('voice-state')).toHaveTextContent('完了')

    const actionCalls = calls(fetchMock, '/api/actions')
    expect(actionCalls).toHaveLength(1)
    expect(actionCalls[0][0]).toBe(`/api/actions/${ISSUE_ACTION.id}/cancel`)
    expect(actionCalls.some(([url]) => String(url).endsWith('/confirm'))).toBe(false)
  })

  it('does not execute on Enter or Escape; Escape cancels', async () => {
    const user = userEvent.setup()
    const fetchMock = setup({ 'POST /api/actions/': () => new Response(null, { status: 204 }) })
    render(<App />)

    await sendText(user, '登録して')
    await screen.findByRole('alertdialog')
    await user.keyboard('{Escape}')

    expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
    expect(calls(fetchMock, '/api/actions').some(([url]) => String(url).endsWith('/confirm'))).toBe(false)
  })

  it('keeps the dialog open with the reason when the write fails, then allows a retry', async () => {
    const user = userEvent.setup()
    let attempt = 0
    const fetchMock = setup({
      'POST /api/actions/': () => {
        attempt += 1
        return attempt === 1
          ? errorResponse(502, 'github_forbidden', 'GitHubに操作を拒否されました。トークンの権限、または対象リポジトリへのアクセス権を確認してください。')
          : jsonResponse({ kind: 'create_issue', repo: 'me/oss-notes', number: 14, url: 'https://github.com/me/oss-notes/issues/14' })
      },
    })
    render(<App />)

    await sendText(user, '登録して')
    const dialog = await screen.findByRole('alertdialog')
    await user.click(within(dialog).getByRole('button', { name: '実行する' }))

    expect(await within(dialog).findByRole('alert')).toHaveTextContent('GitHubに操作を拒否されました')
    expect(screen.getByRole('alertdialog')).toBeInTheDocument()
    expect(screen.queryByTestId('message-notice')).not.toBeInTheDocument()

    await user.click(within(dialog).getByRole('button', { name: '実行する' }))
    expect(await screen.findByTestId('message-notice')).toHaveTextContent('me/oss-notes#14')
    expect(calls(fetchMock, '/api/actions')).toHaveLength(2)
  })

  it('closes the dialog when the outcome of the write is unknown', async () => {
    const user = userEvent.setup()
    setup({
      'POST /api/actions/': () =>
        errorResponse(502, 'github_write_unknown', 'GitHubからの応答を確認できませんでした。GitHub上で確認してからやり直してください。'),
    })
    render(<App />)

    await sendText(user, '登録して')
    const dialog = await screen.findByRole('alertdialog')
    await user.click(within(dialog).getByRole('button', { name: '実行する' }))

    expect(await screen.findByTestId('message-notice')).toHaveTextContent('GitHub上で確認してから')
    expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
  })

  it('posts a comment draft only through the confirmation dialog', async () => {
    const user = userEvent.setup()
    const commentAction: PendingAction = {
      id: 'ffeeddccbbaa99887766554433221100',
      kind: 'create_comment',
      repo: 'tauri-apps/tauri',
      number: 16434,
      body: "Hi, I'd like to work on this.",
      expires_at: '2026-11-30T10:10:00Z',
    }
    const fetchMock = mockFetch({
      'GET /api/status': () => jsonResponse(STATUS_OK),
      'POST /api/chat': () =>
        sseResponse([
          {
            type: 'tool_result',
            tool: 'generate_issue_comment',
            ok: true,
            label: 'コメント案生成: tauri-apps/tauri#16434',
            draft: { repo: 'tauri-apps/tauri', number: 16434, body: "Hi, I'd like to work on this." },
          },
          { type: 'text_delta', delta: 'コメント案を作成しました。' },
          { type: 'done' },
        ]),
      'POST /api/actions/': () =>
        jsonResponse({ kind: 'create_comment', repo: 'tauri-apps/tauri', number: 16434, url: 'https://github.com/tauri-apps/tauri/issues/16434#issuecomment-1' }),
      'POST /api/actions': () => jsonResponse(commentAction, 201),
    })
    render(<App />)

    await sendText(user, 'コメント案を作って')
    const draft = await screen.findByTestId('comment-draft')
    expect(draft).toHaveTextContent("Hi, I'd like to work on this.")
    expect(draft).toHaveTextContent('未投稿')
    await waitFor(() => expect(screen.getByTestId('voice-state')).toHaveTextContent('完了'))
    // Generating a draft neither opens the dialog nor writes.
    expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
    expect(calls(fetchMock, '/api/actions')).toHaveLength(0)

    await user.click(within(draft).getByRole('button', { name: 'このコメントを投稿する…' }))
    const dialog = await screen.findByRole('alertdialog')
    expect(within(dialog).getByTestId('confirm-operation')).toHaveTextContent('Issueへのコメント投稿')
    expect(within(dialog).getByTestId('confirm-repo')).toHaveTextContent('tauri-apps/tauri')
    expect(within(dialog).getByTestId('confirm-issue')).toHaveTextContent('#16434')
    expect(within(dialog).getByLabelText(/投稿する文章/)).toHaveValue("Hi, I'd like to work on this.")
    expect(requestJson(calls(fetchMock, '/api/actions')[0][1])).toEqual({
      kind: 'create_comment',
      repo: 'tauri-apps/tauri',
      number: 16434,
      body: "Hi, I'd like to work on this.",
    })
    expect(calls(fetchMock, '/api/actions')).toHaveLength(1)

    await user.click(within(dialog).getByRole('button', { name: '実行する' }))
    expect(await screen.findByTestId('message-notice')).toHaveTextContent('コメントを投稿しました: tauri-apps/tauri#16434')
    expect(requestJson(calls(fetchMock, '/api/actions')[1][1])).toEqual({
      confirm: true,
      body: "Hi, I'd like to work on this.",
    })
  })
})
