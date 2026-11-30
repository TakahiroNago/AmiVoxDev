import { safeGitHubUrl, type Issue, type Repository } from '../api/client'

export function formatDate(iso: string): string {
  if (!iso) return ''
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return ''
  return d.toLocaleDateString('ja-JP', { year: 'numeric', month: '2-digit', day: '2-digit' })
}

function ExternalLink({ url, children }: { url: string; children: React.ReactNode }) {
  const safe = safeGitHubUrl(url)
  if (!safe) return <span>{children}</span>
  return (
    <a
      href={safe}
      target="_blank"
      rel="noopener noreferrer"
      className="text-accent underline-offset-2 hover:underline"
    >
      {children}
    </a>
  )
}

function Label({ name }: { name: string }) {
  return (
    <span className="rounded-full border border-ink-600 bg-ink-700 px-2 py-0.5 text-[11px] text-slate-300">
      {name}
    </span>
  )
}

interface IssueCardProps {
  issue: Issue
  /** One-line summary written by the AI, if any. */
  summary?: string
  disabled?: boolean
  onShowDetail: (issue: Issue) => void
  /** Sends a follow-up request about this issue. */
  onAsk: (prompt: string) => void
}

export function IssueCard({ issue, summary, disabled, onShowDetail, onAsk }: IssueCardProps) {
  const ref = `${issue.repo}#${issue.number}`
  return (
    <li data-testid="issue-card" className="rounded-lg border border-ink-600 bg-ink-800 p-3">
      <div className="flex items-start justify-between gap-2">
        <h3 className="min-w-0 break-words text-sm font-semibold text-slate-100">
          <ExternalLink url={issue.url}>{issue.title}</ExternalLink>
        </h3>
        <span
          className={`shrink-0 rounded-full px-2 py-0.5 text-[11px] font-medium ${
            issue.state === 'open' ? 'bg-emerald-500/15 text-emerald-300' : 'bg-violet-500/15 text-violet-300'
          }`}
        >
          {issue.state === 'open' ? 'Open' : 'Closed'}
        </span>
      </div>
      <p className="mt-1 font-mono text-xs text-slate-400">
        {ref}
        <span className="ml-2 font-sans">
          更新 {formatDate(issue.updated_at)} ・ コメント {issue.comments}
        </span>
      </p>
      {issue.labels.length > 0 && (
        <div className="mt-2 flex flex-wrap gap-1">
          {issue.labels.map((l) => (
            <Label key={l} name={l} />
          ))}
        </div>
      )}
      {summary && (
        <p data-testid="issue-summary" className="mt-2 border-l-2 border-accent/50 pl-2 text-xs text-slate-300">
          {summary}
        </p>
      )}
      <div className="mt-3 flex flex-wrap gap-2">
        <button
          type="button"
          onClick={() => onShowDetail(issue)}
          className="rounded-md border border-ink-600 px-2.5 py-1 text-xs text-slate-200 hover:bg-ink-700"
        >
          詳細を見る
        </button>
        <button
          type="button"
          disabled={disabled}
          onClick={() => onAsk(`${ref} の内容を初心者向けに説明して`)}
          className="rounded-md border border-ink-600 px-2.5 py-1 text-xs text-slate-200 hover:bg-ink-700 disabled:opacity-40"
        >
          説明して
        </button>
        <button
          type="button"
          disabled={disabled}
          onClick={() => onAsk(`${ref} の難易度と実装方針を分析して`)}
          className="rounded-md border border-ink-600 px-2.5 py-1 text-xs text-slate-200 hover:bg-ink-700 disabled:opacity-40"
        >
          分析して
        </button>
      </div>
    </li>
  )
}

export function RepoCard({ repo }: { repo: Repository }) {
  return (
    <li data-testid="repo-card" className="rounded-lg border border-ink-600 bg-ink-800 p-3">
      <h3 className="break-words font-mono text-sm font-semibold text-slate-100">
        <ExternalLink url={repo.url}>{repo.full_name}</ExternalLink>
        {repo.archived && <span className="ml-2 font-sans text-[11px] text-amber-300">アーカイブ済み</span>}
      </h3>
      {repo.description && <p className="mt-1 break-words text-xs text-slate-300">{repo.description}</p>}
      <p className="mt-2 text-xs text-slate-400">
        {repo.language && <span className="mr-3">{repo.language}</span>}
        <span className="mr-3">★ {repo.stars.toLocaleString('ja-JP')}</span>
        <span className="mr-3">Open Issue {repo.open_issues.toLocaleString('ja-JP')}</span>
        {repo.pushed_at && <span>最終Push {formatDate(repo.pushed_at)}</span>}
      </p>
    </li>
  )
}
