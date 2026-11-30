import type { VoiceState } from '../types'

/**
 * State machine for the voice interaction.
 *
 *   idle ──RECORD_START──▶ recording ──RECORD_STOP──▶ transcribing ──TRANSCRIBED──▶ idle
 *                              │ RECORD_CANCEL ▶ idle        │ CANCEL ▶ idle
 *   idle/completed/error ──SUBMIT──▶ processing ──DONE──▶ completed
 *                                        │ NEED_CONFIRMATION ▶ waiting_confirmation
 *   idle/completed/error ──NEED_CONFIRMATION──▶ waiting_confirmation
 *   waiting_confirmation ──CONFIRMATION_RESOLVED──▶ completed
 *   any ──FAIL──▶ error        any ──RESET──▶ idle
 *
 * After TRANSCRIBED the machine returns to idle on purpose: the recognized
 * text sits in the editable draft and nothing is sent to the AI until the
 * user submits it.
 */
export interface VoiceMachine {
  state: VoiceState
  error: string | null
}

export type VoiceEvent =
  | { type: 'RECORD_START' }
  | { type: 'RECORD_STOP' }
  | { type: 'RECORD_CANCEL' }
  | { type: 'TRANSCRIBED' }
  | { type: 'CANCEL' }
  | { type: 'SUBMIT' }
  | { type: 'NEED_CONFIRMATION' }
  | { type: 'CONFIRMATION_RESOLVED' }
  | { type: 'DONE' }
  | { type: 'FAIL'; message: string }
  | { type: 'RESET' }

export const initialVoiceMachine: VoiceMachine = { state: 'idle', error: null }

const RESTING: VoiceState[] = ['idle', 'completed', 'error']

function to(state: VoiceState): VoiceMachine {
  return { state, error: null }
}

export function voiceReducer(m: VoiceMachine, e: VoiceEvent): VoiceMachine {
  switch (e.type) {
    case 'FAIL':
      return { state: 'error', error: e.message }
    case 'RESET':
      return initialVoiceMachine
    case 'RECORD_START':
      return RESTING.includes(m.state) ? to('recording') : m
    case 'RECORD_STOP':
      return m.state === 'recording' ? to('transcribing') : m
    case 'RECORD_CANCEL':
      return m.state === 'recording' ? to('idle') : m
    case 'TRANSCRIBED':
      return m.state === 'transcribing' ? to('idle') : m
    case 'CANCEL':
      return m.state === 'transcribing' || m.state === 'processing' ? to('idle') : m
    case 'SUBMIT':
      return RESTING.includes(m.state) ? to('processing') : m
    case 'NEED_CONFIRMATION':
      // From processing when the AI proposes a write, or from a resting state
      // when the user asks to post a draft.
      return m.state === 'processing' || RESTING.includes(m.state) ? to('waiting_confirmation') : m
    case 'CONFIRMATION_RESOLVED':
      return m.state === 'waiting_confirmation' ? to('completed') : m
    case 'DONE':
      return m.state === 'processing' ? to('completed') : m
  }
}

/** True while the app is busy and a new recording or submission must wait. */
export function isBusy(state: VoiceState): boolean {
  return !RESTING.includes(state)
}
