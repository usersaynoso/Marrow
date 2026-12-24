import { useQuery } from '@tanstack/react-query'

import { api } from './api'
import { useMe } from './session'
import type { QueueItem } from './types'

/** A download's state as it is shown: its status, or paused. */
export type QueueState = QueueItem['status'] | 'paused'

/** Still in the hands of its download client. */
export const onItsWay = (row: QueueItem) => row.status === 'downloading' || row.status === 'queued' || row.status === 'stalled'

export const queueState = (row: QueueItem): QueueState => (onItsWay(row) && row.paused ? 'paused' : row.status)

/**
 * The download queue, shared by the Activity page and the side menu. The
 * event stream refreshes it; the interval is for when that is interrupted.
 */
export function useQueue<T = QueueItem[]>(select?: (rows: QueueItem[]) => T) {
  const { can } = useMe()
  return useQuery({ queryKey: ['queue'], queryFn: () => api.get<QueueItem[]>('/queue'), refetchInterval: 30_000, enabled: can('editor'), select })
}
