import { describe, expect, test } from 'bun:test'
import { boardColumn } from './board'

describe('Run board state mapping', () => {
  test('places every supported Workload state and keeps unknown states visible', () => {
    const cases: Record<string, string> = {
      pending: '待機中',
      queued: '待機中',
      provisioning: '待機中',
      running: '実行中',
      waiting_approval: '承認待ち',
      succeeded: '完了',
      failed: '終了',
      cancelled: '終了',
      timed_out: '終了',
      future_state: 'その他',
    }
    for (const [state, expected] of Object.entries(cases)) {
      expect(boardColumn(state)).toBe(expected)
    }
  })
})
