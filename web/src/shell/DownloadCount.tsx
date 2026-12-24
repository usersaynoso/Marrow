import { ArrowDown, Clock } from 'lucide-react'

import { onItsWay, queueState, useQueue, type QueueState } from '@/lib/queue'
import type { QueueItem } from '@/lib/types'
import { Badge } from '@/ui/kit'

const names: [QueueState, string][] = [
  ['downloading', 'downloading'],
  ['queued', 'queued'],
  ['paused', 'paused'],
  ['stalled', 'stalled'],
]

function count(rows: QueueItem[]) {
  const active = rows.filter(onItsWay)
  const by = (s: QueueState) => active.filter((row) => queueState(row) === s).length
  const downloading = by('downloading')
  return {
    downloading,
    waiting: active.length - downloading,
    label: names.flatMap(([s, name]) => (by(s) ? [`${by(s)} ${name}`] : [])).join(', '),
  }
}

/** The side menu's counter: what is downloading now, and what is waiting its turn. */
export function DownloadCount() {
  const { data } = useQueue(count)
  if (!data?.label) return null
  return (
    <span className="ml-auto flex items-center gap-1 tabular-nums" title={data.label}>
      <span className="sr-only">{`, ${data.label}`}</span>
      {data.downloading > 0 && (
        <Badge tone="accent">
          <span aria-hidden className="inline-flex items-center gap-0.5">
            <ArrowDown />
            {data.downloading}
          </span>
        </Badge>
      )}
      {data.waiting > 0 && (
        <Badge>
          <span aria-hidden className="inline-flex items-center gap-0.5">
            <Clock />
            {data.waiting}
          </span>
        </Badge>
      )}
    </span>
  )
}
