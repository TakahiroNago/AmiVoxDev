import type { CommentDraft, Issue, Repository } from './api/client'

/** States of the voice interaction, shown on the mic button and status line. */
export type VoiceState =
  | 'idle'
  | 'recording'
  | 'transcribing'
  | 'processing'
  | 'waiting_confirmation'
  | 'completed'
  | 'error'

export const VOICE_STATE_LABEL: Record<VoiceState, string> = {
  idle: '待機中',
  recording: '録音中',
  transcribing: '音声を認識中',
  processing: 'AIが処理中',
  waiting_confirmation: '確認待ち',
  completed: '完了',
  error: 'エラー',
}

export interface UserMessage {
  id: string
  role: 'user'
  text: string
  /** How the text was entered. */
  source: 'voice' | 'text'
}

export interface AssistantMessage {
  id: string
  role: 'assistant'
  text: string
  /** True while the answer is still arriving. */
  streaming: boolean
  /** What the agent is doing right now, e.g. "Issue検索". */
  activity: string | null
  issues: Issue[]
  repos: Repository[]
  /** One-line AI summaries keyed by "owner/name#number". */
  summaries: Record<string, string>
  drafts: CommentDraft[]
  error: string | null
}

/** A note about something that happened outside the AI, such as a write. */
export interface NoticeMessage {
  id: string
  role: 'notice'
  ok: boolean
  text: string
  url?: string
}

export type Message = UserMessage | AssistantMessage | NoticeMessage

export interface HistoryEntry {
  id: string
  label: string
  at: Date
  ok: boolean
}

export function issueKey(repo: string, number: number): string {
  return `${repo}#${number}`
}
