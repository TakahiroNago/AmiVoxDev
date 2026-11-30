import { render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it, vi } from 'vitest'
import type { Issue, IssueDetail, Repository } from '../api/client'
import { errorResponse, jsonResponse, mockFetch } from '../test/fakeMedia'
import { IssueCard, RepoCard } from './GitHubResults'
import { IssueDetailPanel } from './IssueDetailPanel'

const ISSUE: Issue = {
  repo: 'tauri-apps/tauri',
  number: 16434,
  title: 'macOS title bar height changes',
  state: 'open',
  url: 'https://github.com/tauri-apps/tauri/issues/16434',
  labels: ['type: bug', 'help wanted'],
  author: 'alice',
  comments: 5,
  created_at: '2026-10-01T00:00:00Z',
  updated_at: '2026-11-20T12:37:12Z',
}

const REPO: Repository = {
  full_name: 'tauri-apps/tauri',
  description: 'Build smaller, faster, and more secure desktop apps',
  url: 'https://github.com/tauri-apps/tauri',
  language: 'Rust',
  stars: 113271,
  forks: 3000,
  open_issues: 1304,
  topics: ['rust'],
  license: 'MIT',
  archived: false,
  pushed_at: '2026-11-29T00:00:00Z',
  updated_at: '2026-11-29T00:00:00Z',
}

describe('IssueCard', () => {
  it('shows title, repository, number, labels, update date and the AI summary', () => {
    render(
      <ul>
        <IssueCard issue={ISSUE} summary="フルスクリーン切替時の表示崩れ" onShowDetail={vi.fn()} onAsk={vi.fn()} />
      </ul>,
    )
    const card = screen.getByTestId('issue-card')
    expect(card).toHaveTextContent('macOS title bar height changes')
    expect(card).toHaveTextContent('tauri-apps/tauri#16434')
    expect(card).toHaveTextContent('help wanted')
    expect(card).toHaveTextContent('type: bug')
    expect(card).toHaveTextContent('2026/11/20')
    expect(card).toHaveTextContent('Open')
    expect(screen.getByTestId('issue-summary')).toHaveTextContent('フルスクリーン切替時の表示崩れ')
  })

  it('opens the GitHub link in a new tab without leaking the opener', () => {
    render(
      <ul>
        <IssueCard issue={ISSUE} onShowDetail={vi.fn()} onAsk={vi.fn()} />
      </ul>,
    )
    const link = screen.getByRole('link', { name: ISSUE.title })
    expect(link).toHaveAttribute('href', ISSUE.url)
    expect(link).toHaveAttribute('target', '_blank')
    expect(link).toHaveAttribute('rel', 'noopener noreferrer')
  })

  it.each(['javascript:alert(1)', 'https://evil.example/tauri-apps/tauri/issues/1', 'http://github.com/a/b', 'not a url'])(
    'does not turn an untrusted URL into a link: %s',
    (url) => {
      render(
        <ul>
          <IssueCard issue={{ ...ISSUE, url }} onShowDetail={vi.fn()} onAsk={vi.fn()} />
        </ul>,
      )
      expect(screen.queryByRole('link')).not.toBeInTheDocument()
      expect(screen.getByTestId('issue-card')).toHaveTextContent(ISSUE.title)
    },
  )

  it('offers detail and follow-up actions', async () => {
    const onShowDetail = vi.fn()
    const onAsk = vi.fn()
    render(
      <ul>
        <IssueCard issue={ISSUE} onShowDetail={onShowDetail} onAsk={onAsk} />
      </ul>,
    )
    await userEvent.click(screen.getByRole('button', { name: '詳細を見る' }))
    expect(onShowDetail).toHaveBeenCalledWith(ISSUE)

    await userEvent.click(screen.getByRole('button', { name: '分析して' }))
    expect(onAsk).toHaveBeenCalledWith('tauri-apps/tauri#16434 の難易度と実装方針を分析して')
  })
})

describe('RepoCard', () => {
  it('shows name, description, language and stars with a safe link', () => {
    render(
      <ul>
        <RepoCard repo={REPO} />
      </ul>,
    )
    const card = screen.getByTestId('repo-card')
    expect(card).toHaveTextContent('tauri-apps/tauri')
    expect(card).toHaveTextContent('Rust')
    expect(card).toHaveTextContent('113,271')
    expect(within(card).getByRole('link')).toHaveAttribute('rel', 'noopener noreferrer')
  })
})

describe('IssueDetailPanel', () => {
  const DETAIL: IssueDetail = {
    ...ISSUE,
    body: 'Steps:\n1. Enter fullscreen\n<img src=x onerror=alert(1)> <script>alert(2)</script>',
    body_truncated: true,
    comment_list: [{ author: 'bob', body: 'Same on macOS 15', created_at: '2026-11-02T00:00:00Z', url: '' }],
  }

  it('loads and shows the body and comments as plain text', async () => {
    const fetchMock = mockFetch({ 'GET /api/github/repos/': () => jsonResponse(DETAIL) })
    const { container } = render(<IssueDetailPanel issue={ISSUE} onClose={vi.fn()} />)

    const body = await screen.findByTestId('issue-body')
    expect(fetchMock.mock.calls[0][0]).toBe('/api/github/repos/tauri-apps/tauri/issues/16434')
    expect(body).toHaveTextContent('Enter fullscreen')
    // Markup inside the issue body is shown as text, never interpreted.
    expect(body).toHaveTextContent('<script>alert(2)</script>')
    expect(container.querySelector('script')).toBeNull()
    expect(container.querySelector('img')).toBeNull()

    const dialog = screen.getByRole('dialog', { name: 'Issue詳細' })
    expect(dialog).toHaveTextContent('alice')
    expect(dialog).toHaveTextContent('Same on macOS 15')
    expect(dialog).toHaveTextContent('全5件中 1件')
    expect(dialog).toHaveTextContent('途中まで表示')
  })

  it('shows the error from the server', async () => {
    mockFetch({
      'GET /api/github/repos/': () =>
        errorResponse(404, 'github_not_found', 'GitHub上で対象が見つかりませんでした。'),
    })
    render(<IssueDetailPanel issue={ISSUE} onClose={vi.fn()} />)
    expect(await screen.findByRole('alert')).toHaveTextContent('GitHub上で対象が見つかりませんでした。')
  })

  it('closes with the button and the Escape key', async () => {
    mockFetch({ 'GET /api/github/repos/': () => jsonResponse(DETAIL) })
    const onClose = vi.fn()
    render(<IssueDetailPanel issue={ISSUE} onClose={onClose} />)
    await screen.findByTestId('issue-body')

    await userEvent.click(screen.getByRole('button', { name: '閉じる' }))
    await userEvent.keyboard('{Escape}')
    expect(onClose).toHaveBeenCalledTimes(2)
  })

  it('refuses a malformed repository name without calling the API', async () => {
    const fetchMock = mockFetch({})
    render(<IssueDetailPanel issue={{ ...ISSUE, repo: '../../admin' }} onClose={vi.fn()} />)
    expect(await screen.findByRole('alert')).toHaveTextContent('Issueの指定が正しくありません。')
    expect(fetchMock).not.toHaveBeenCalled()
  })
})
