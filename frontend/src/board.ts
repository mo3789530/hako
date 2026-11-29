export const boardColumns = [
  { title: '待機中', states: ['pending', 'queued', 'provisioning'] },
  { title: '実行中', states: ['running'] },
  { title: '承認待ち', states: ['waiting_approval'] },
  { title: '完了', states: ['succeeded'] },
  { title: '終了', states: ['failed', 'cancelled', 'timed_out'] },
]

export function boardColumn(state: string): string {
  return boardColumns.find((column) => column.states.includes(state))?.title ?? 'その他'
}
