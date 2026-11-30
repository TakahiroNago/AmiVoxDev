import { describe, expect, it } from 'vitest'
import { initialVoiceMachine, isBusy, voiceReducer, type VoiceEvent, type VoiceMachine } from './voiceMachine'

function run(events: VoiceEvent[], from: VoiceMachine = initialVoiceMachine): VoiceMachine {
  return events.reduce(voiceReducer, from)
}

describe('voiceReducer', () => {
  it('follows the record → transcribe → review path and waits for the user', () => {
    expect(run([{ type: 'RECORD_START' }]).state).toBe('recording')
    expect(run([{ type: 'RECORD_START' }, { type: 'RECORD_STOP' }]).state).toBe('transcribing')
    // Recognition alone never moves on to AI processing.
    expect(run([{ type: 'RECORD_START' }, { type: 'RECORD_STOP' }, { type: 'TRANSCRIBED' }]).state).toBe('idle')
  })

  it('follows the submit → processing → completed path', () => {
    expect(run([{ type: 'SUBMIT' }]).state).toBe('processing')
    expect(run([{ type: 'SUBMIT' }, { type: 'DONE' }]).state).toBe('completed')
  })

  it('waits for confirmation before a write and completes once resolved', () => {
    const waiting = run([{ type: 'SUBMIT' }, { type: 'NEED_CONFIRMATION' }])
    expect(waiting.state).toBe('waiting_confirmation')
    expect(isBusy(waiting.state)).toBe(true)
    expect(voiceReducer(waiting, { type: 'CONFIRMATION_RESOLVED' }).state).toBe('completed')
  })

  it('waits for confirmation when the user posts a draft from a resting state', () => {
    expect(run([{ type: 'NEED_CONFIRMATION' }]).state).toBe('waiting_confirmation')
    expect(run([{ type: 'SUBMIT' }, { type: 'DONE' }, { type: 'NEED_CONFIRMATION' }]).state).toBe('waiting_confirmation')
    // A recording in progress is never interrupted by a confirmation.
    const recording = run([{ type: 'RECORD_START' }])
    expect(voiceReducer(recording, { type: 'NEED_CONFIRMATION' })).toBe(recording)
  })

  it('cannot start recording or submit while a confirmation is pending', () => {
    const waiting = run([{ type: 'SUBMIT' }, { type: 'NEED_CONFIRMATION' }])
    expect(voiceReducer(waiting, { type: 'RECORD_START' })).toBe(waiting)
    expect(voiceReducer(waiting, { type: 'SUBMIT' })).toBe(waiting)
    expect(voiceReducer(waiting, { type: 'DONE' })).toBe(waiting)
    expect(voiceReducer(waiting, { type: 'CANCEL' })).toBe(waiting)
  })

  it('cancels a recording without transcribing', () => {
    expect(run([{ type: 'RECORD_START' }, { type: 'RECORD_CANCEL' }]).state).toBe('idle')
  })

  it('cancels recognition and processing', () => {
    expect(run([{ type: 'RECORD_START' }, { type: 'RECORD_STOP' }, { type: 'CANCEL' }]).state).toBe('idle')
    expect(run([{ type: 'SUBMIT' }, { type: 'CANCEL' }]).state).toBe('idle')
  })

  it('records an error message and can start again from the error state', () => {
    const failed = run([{ type: 'RECORD_START' }, { type: 'FAIL', message: '音声を聞き取れませんでした。' }])
    expect(failed).toEqual({ state: 'error', error: '音声を聞き取れませんでした。' })
    const again = voiceReducer(failed, { type: 'RECORD_START' })
    expect(again).toEqual({ state: 'recording', error: null })
  })

  it('ignores events that are invalid for the current state', () => {
    const recording = run([{ type: 'RECORD_START' }])
    expect(voiceReducer(recording, { type: 'SUBMIT' })).toBe(recording)
    expect(voiceReducer(recording, { type: 'RECORD_START' })).toBe(recording)
    expect(voiceReducer(recording, { type: 'DONE' })).toBe(recording)
    expect(voiceReducer(initialVoiceMachine, { type: 'RECORD_STOP' })).toBe(initialVoiceMachine)
    expect(voiceReducer(initialVoiceMachine, { type: 'TRANSCRIBED' })).toBe(initialVoiceMachine)
    expect(voiceReducer(initialVoiceMachine, { type: 'CONFIRMATION_RESOLVED' })).toBe(initialVoiceMachine)

    const processing = run([{ type: 'SUBMIT' }])
    expect(voiceReducer(processing, { type: 'RECORD_START' })).toBe(processing)
    expect(voiceReducer(processing, { type: 'SUBMIT' })).toBe(processing)
  })

  it('resets to idle from any state', () => {
    expect(run([{ type: 'SUBMIT' }, { type: 'RESET' }])).toEqual(initialVoiceMachine)
    expect(run([{ type: 'FAIL', message: 'x' }, { type: 'RESET' }])).toEqual(initialVoiceMachine)
  })

  it('reports busy states', () => {
    expect(isBusy('idle')).toBe(false)
    expect(isBusy('completed')).toBe(false)
    expect(isBusy('error')).toBe(false)
    expect(isBusy('recording')).toBe(true)
    expect(isBusy('transcribing')).toBe(true)
    expect(isBusy('processing')).toBe(true)
  })
})
