// "Watch now": offers to play a download that has not finished, in the queue
// and on a title's page. The page it opens is pages/Watch.tsx.

import { useQuery } from '@tanstack/react-query'
import { MonitorPlay } from 'lucide-react'
import { useNavigate } from 'react-router'

import { api } from '@/lib/api'
import { pad2 } from '@/lib/format'
import { useMe, useRuntime } from '@/lib/session'
import type { Episode, ItemDetail, QueueItem } from '@/lib/types'
import { itemSlots } from '@/pages/Item'
import { Button, IconButton } from '@/ui/kit'

/** The download clients that can say which parts of a file have arrived. */
const early = ['qbittorrent', 'nzbget']
const arriving: QueueItem['status'][] = ['queued', 'downloading', 'stalled']
const finished: QueueItem['status'][] = ['completed', 'importing', 'imported']

/** Whether a queue row can be offered. Windows cannot open a file that is still arriving without getting in the import's way. */
function useCanWatch() {
  const windows = useRuntime()?.os === 'windows'
  return (row: QueueItem) => finished.includes(row.status) || (arriving.includes(row.status) && !windows && early.includes(row.client_kind ?? ''))
}

const watchPath = (id: number, e?: Episode) => `/watch/${id}${e ? `?season=${e.season_number}&episode=${e.episode_number}` : ''}`

/** The button on a row of the download queue. */
export function WatchButton({ row }: { row: QueueItem }) {
  const canWatch = useCanWatch()
  const navigate = useNavigate()
  if (!canWatch(row)) return null
  return (
    <IconButton label={`Watch now: ${row.item_title ?? row.release_title}`} onClick={() => navigate(watchPath(row.id))}>
      <MonitorPlay />
    </IconButton>
  )
}

/** A title's downloads that can be watched and are not in the library yet. Only editors can see the queue. */
function useDownloads(itemID: number) {
  const { can } = useMe()
  const canWatch = useCanWatch()
  const q = useQuery({ queryKey: ['queue'], queryFn: () => api.get<QueueItem[]>('/queue'), enabled: can('editor'), staleTime: 30_000 })
  return (q.data ?? []).filter((r) => r.media_item_id === itemID && r.status !== 'imported' && canWatch(r))
}

function ItemWatch({ d }: { d: ItemDetail }) {
  const rows = useDownloads(d.item.id)
  // With several downloads on the go each episode has its own button below.
  if (rows.length === 0 || (d.item.media_type === 'tv' && rows.length > 1)) return null
  const ids = rows[0].episode_ids ?? []
  const only = ids.length === 1 ? d.seasons.flatMap((s) => s.episodes).find((e) => e.id === ids[0]) : undefined
  return (
    <Button variant={d.files.length ? 'glass' : 'primary'} icon={<MonitorPlay />} to={watchPath(rows[0].id, only)}>
      {only ? `Watch S${pad2(only.season_number)}E${pad2(only.episode_number)} now` : 'Watch now'}
    </Button>
  )
}

function EpisodeWatch({ d, e }: { d: ItemDetail; e: Episode }) {
  const navigate = useNavigate()
  const row = useDownloads(d.item.id).find((r) => r.episode_ids?.includes(e.id))
  if (!row) return null
  return (
    // On a phone the row has no room: the download's own button, above, offers the same.
    <IconButton className="max-sm:hidden" label={`Watch S${pad2(e.season_number)}E${pad2(e.episode_number)} now, while it downloads`} onClick={() => navigate(watchPath(row.id, e))}>
      <MonitorPlay />
    </IconButton>
  )
}

/** Beside a download on the title's page. */
function DownloadWatch({ d, id }: { d: ItemDetail; id: number }) {
  const row = useDownloads(d.item.id).find((r) => r.id === id)
  const navigate = useNavigate()
  if (!row) return null
  return (
    <IconButton className="-my-2" label={`Watch now: ${row.release_title}`} onClick={() => navigate(watchPath(row.id))}>
      <MonitorPlay />
    </IconButton>
  )
}

const prev = { ...itemSlots }
itemSlots.actions = (d) => (
  <>
    {prev.actions?.(d)}
    <ItemWatch d={d} />
  </>
)
itemSlots.downloadActions = (d, id) => <DownloadWatch d={d} id={id} />
itemSlots.episodeActions = (d, e) => (
  <>
    {prev.episodeActions?.(d, e)}
    <EpisodeWatch d={d} e={e} />
  </>
)
