// What is on its way for one title: a panel for the page, and the state of
// each episode for its row. Anyone who can open the title can see it.

import { useQuery } from '@tanstack/react-query'
import { useCallback, useState, type ReactNode } from 'react'
import { Link } from 'react-router'

import { api } from '@/lib/api'
import { fmtAgo, fmtBytes, fmtDuration } from '@/lib/format'
import { useTopic } from '@/lib/live'
import { useMe } from '@/lib/session'
import type { Episode, ItemDetail, QueueItem } from '@/lib/types'
import { Badge, Button, Panel, Section, cx } from '@/ui/kit'

import { episodeCode } from './facts'

export type TitleDownload = Pick<QueueItem, 'id' | 'episode_ids' | 'release_title' | 'size_bytes' | 'status' | 'paused' | 'progress' | 'updated_at'> & {
  /** Why it is stuck, or failed. Only editors are told. */
  reason: string
}

const SHOWN = 3

/** Kept fresh by the event stream, which refreshes everything under ['item']. */
export function useDownloads(id: number) {
  return useQuery({ queryKey: ['item', id, 'downloads'], queryFn: () => api.get<TitleDownload[]>(`/library/${id}/downloads`), refetchInterval: (q) => (q.state.data?.length ? 30000 : false) }).data
}

const percent = (d: TitleDownload) => Math.floor(d.progress * 100)
const arriving = (d: TitleDownload) => d.status === 'downloading' || d.status === 'queued' || d.status === 'stalled'

function stateOf(d: TitleDownload): { name: string; tone: 'neutral' | 'accent' | 'warn' | 'bad' } {
  if (arriving(d) && d.paused) return { name: 'Paused', tone: 'warn' }
  switch (d.status) {
    case 'queued':
      return { name: 'Queued', tone: 'neutral' }
    case 'stalled':
      return { name: 'Stalled', tone: 'warn' }
    case 'completed':
      return { name: 'Waiting to import', tone: 'accent' }
    case 'importing':
      return { name: 'Importing', tone: 'accent' }
    case 'quarantined':
      return { name: 'Needs a look', tone: 'warn' }
    case 'failed':
      return { name: 'Failed', tone: 'bad' }
    default:
      return { name: 'Downloading', tone: 'accent' }
  }
}

/** The state of an episode that is on its way, in place of "Wanted". */
export function DownloadBadge({ d }: { d: TitleDownload }) {
  const s = stateOf(d)
  return <Badge tone={s.tone}>{arriving(d) && d.status !== 'queued' ? `${s.name} ${percent(d)}%` : s.name}</Badge>
}

/**
 * Which download brings which episode. A season pack's unmonitored episodes are
 * not kept when it is imported, so they are not on their way, unless none of
 * its episodes is monitored: then it was chosen by hand and all of it is kept.
 * One that failed brings nothing.
 */
export function downloadsByEpisode(list: TitleDownload[] | undefined, d: ItemDetail) {
  const monitored = new Set(d.seasons.flatMap((s) => s.episodes).filter((e) => e.monitored).map((e) => e.id))
  const out = new Map<number, TitleDownload>()
  for (const q of list ?? []) {
    if (q.status === 'failed') continue
    const ids = q.episode_ids ?? []
    const wanted = ids.filter((id) => monitored.has(id))
    for (const id of wanted.length ? wanted : ids) out.set(id, q)
  }
  return out
}

/** "S03E04", "Season 3" or "8 episodes". */
function covers(q: TitleDownload, d: ItemDetail): string {
  const ids = new Set(q.episode_ids ?? [])
  if (ids.size === 0) return ''
  const eps: Episode[] = d.seasons.flatMap((s) => s.episodes).filter((e) => ids.has(e.id))
  if (eps.length === 1) return episodeCode(eps[0], d.item.ordering_type)
  const season = d.seasons.find((s) => s.season_number === eps[0]?.season_number)
  if (season && eps.length === season.episodes.length && eps.every((e) => e.season_number === season.season_number)) return `Season ${season.season_number}`
  return `${ids.size} episodes`
}

export function Downloads({ d, list, actions }: { d: ItemDetail; list: TitleDownload[] | undefined; actions?: (download: number) => ReactNode }) {
  const { can } = useMe()
  const id = d.item.id
  const [all, setAll] = useState(false)
  // Speed and time left only ever arrive on the event stream.
  const [live, setLive] = useState<Record<number, { speed?: number; eta?: number }>>({})
  useTopic(
    'queue',
    useCallback(
      (data: unknown) => {
        const e = data as { op?: string; id?: number; item?: number; speed?: number; eta?: number }
        if (e.op === 'progress' && e.id && e.item === id) setLive((cur) => ({ ...cur, [e.id!]: { speed: e.speed, eta: e.eta } }))
      },
      [id],
    ),
  )
  if (!list?.length) return null
  const failed = list.filter((q) => q.status === 'failed').length
  const shown = all ? list : list.slice(0, SHOWN)
  return (
    <Section
      title="Downloads"
      actions={
        can('editor') && (
          <Link to="/activity" className="text-[13px] font-medium text-accent hover:underline">
            Open Activity
          </Link>
        )
      }
    >
      <Panel className="divide-y divide-line">
        {shown.map((q) => {
          const s = stateOf(q)
          const l = q.status === 'downloading' && !q.paused ? live[q.id] : undefined
          const pct = percent(q)
          const what = covers(q, d)
          const facts = [arriving(q) ? `${pct}%` : '', l?.speed ? `${fmtBytes(l.speed)}/s` : '', l?.eta && l.eta > 0 ? `${fmtDuration(Math.max(60, l.eta))} left` : '', q.size_bytes ? fmtBytes(q.size_bytes) : '', q.status === 'failed' ? fmtAgo(q.updated_at) : ''].filter(Boolean)
          return (
            <div key={q.id} className="p-3.5">
              <div className="flex items-center gap-3">
                {what && <span className="shrink-0 text-[13px] font-medium">{what}</span>}
                <p className="min-w-0 flex-1 truncate font-mono text-xs text-muted" title={q.release_title}>
                  {q.release_title}
                </p>
                {actions?.(q.id)}
                <Badge tone={s.tone}>{s.name}</Badge>
              </div>
              {arriving(q) && (
                <div className="mt-2 h-1.5 overflow-hidden rounded-full bg-ink/10" role="progressbar" aria-valuenow={pct} aria-valuemin={0} aria-valuemax={100} aria-label={`${q.release_title} progress`}>
                  <div className={cx('h-full rounded-full transition-[width] duration-500', s.tone === 'warn' ? 'bg-warn' : 'bg-accent')} style={{ width: `${pct}%` }} />
                </div>
              )}
              <p className="mt-1.5 text-xs text-muted tabular-nums">{facts.join(' · ')}</p>
              {q.reason && <p className={`mt-1 text-xs break-words ${s.tone === 'bad' ? 'text-bad' : 'text-warn'}`}>{q.reason}</p>}
            </div>
          )
        })}
      </Panel>
      {list.length > SHOWN && (
        <Button variant="quiet" size="sm" className="mt-2" aria-expanded={all} onClick={() => setAll(!all)}>
          {all ? 'Show fewer' : `Show all ${list.length} downloads${failed ? ` (${failed} failed)` : ''}`}
        </Button>
      )}
    </Section>
  )
}
