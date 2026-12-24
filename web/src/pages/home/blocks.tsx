import { useQuery } from '@tanstack/react-query'
import { useCallback, useState } from 'react'
import { Link } from 'react-router'

import { api } from '@/lib/api'
import { fmtBytes, fmtDuration, fmtIsoDate } from '@/lib/format'
import { useTopic } from '@/lib/live'
import { useMe } from '@/lib/session'
import type { LibraryRow, QueueItem } from '@/lib/types'
import { Button, Panel, Section } from '@/ui/kit'

import { byDay, EntryRow, isoDay, type Entry } from '../calendar/entries'

type Live = { speed?: number; eta?: number; progress?: number }

const order = ['downloading', 'importing', 'stalled', 'queued']
const stateName: Record<string, string> = { importing: 'Importing', stalled: 'Stalled', queued: 'Queued' }

/** Up to five downloads under way, with their progress as it happens. */
export function DownloadingNow() {
  const { can } = useMe()
  const q = useQuery({ queryKey: ['queue'], queryFn: () => api.get<QueueItem[]>('/queue'), refetchInterval: 30000, enabled: can('editor') })
  const [live, setLive] = useState<Record<number, Live>>({})
  useTopic(
    'queue',
    useCallback((d: unknown) => {
      const e = d as { op?: string; id?: number } & Live
      if (e.op === 'progress' && e.id) setLive((cur) => ({ ...cur, [e.id!]: { speed: e.speed, eta: e.eta, progress: e.progress } }))
    }, []),
  )
  const active = (q.data ?? []).filter((r) => order.includes(r.status)).sort((a, b) => order.indexOf(a.status) - order.indexOf(b.status))
  if (active.length === 0) return null
  const shown = active.slice(0, 5)
  return (
    <Section
      title="Downloading now"
      actions={
        <Button size="sm" variant="quiet" to="/activity">
          {active.length > shown.length ? `See all ${active.length}` : 'Open Activity'}
        </Button>
      }
    >
      <Panel className="divide-y divide-line">
        {shown.map((r) => {
          const l = r.status === 'downloading' && !r.paused ? live[r.id] : undefined
          const pct = Math.round((l?.progress ?? r.progress) * 100)
          const title = r.item_title ?? r.release_title
          const facts = [r.paused && r.status !== 'importing' ? 'Paused' : stateName[r.status], `${pct}%`, l?.speed ? `${fmtBytes(l.speed)}/s` : '', l?.eta && l.eta > 0 ? `${fmtDuration(l.eta)} left` : '']
          return (
            <Link key={r.id} to="/activity" className="block px-4 py-3 first:rounded-t-[13px] last:rounded-b-[13px] hover:bg-raised">
              <span className="flex items-baseline justify-between gap-3">
                <span className="truncate text-sm font-medium" title={r.release_title}>
                  {title}
                </span>
                <span className="shrink-0 text-xs text-muted tabular-nums">{facts.filter(Boolean).join(' · ')}</span>
              </span>
              <span className="mt-2 block h-1.5 overflow-hidden rounded-full bg-ink/10" role="progressbar" aria-valuenow={pct} aria-valuemin={0} aria-valuemax={100} aria-label={`${title} progress`}>
                <span className="block h-full rounded-full bg-accent transition-[width] duration-500" style={{ width: `${pct}%` }} />
              </span>
            </Link>
          )
        })}
      </Panel>
    </Section>
  )
}

const MOST = 8

/** What airs or comes out in the next seven days. */
export function ComingUp() {
  const now = new Date()
  const day = (n: number) => isoDay(new Date(now.getFullYear(), now.getMonth(), now.getDate() + n))
  const [today, tomorrow, last] = [day(0), day(1), day(6)]
  const q = useQuery({ queryKey: ['calendar', today, last, true], queryFn: () => api.get<Entry[]>(`/calendar?from=${today}&to=${last}&monitored=1`) })
  const list = q.data ?? []
  if (list.length === 0) return null
  const days = [...byDay(list.slice(0, MOST))]
  return (
    <Section
      title="Coming up"
      actions={
        <Button size="sm" variant="quiet" to="/calendar">
          {list.length > MOST ? `See all ${list.length}` : 'Open the calendar'}
        </Button>
      }
    >
      <Panel className="divide-y divide-line">
        {days.map(([date, entries]) => (
          <div key={date} className="gap-3 px-2 py-2 sm:flex">
            <h3 title={fmtIsoDate(date, true)} className="shrink-0 px-2 py-1.5 text-[13px] font-semibold sm:w-28 sm:py-2.5">
              {date === today ? 'Today' : date === tomorrow ? 'Tomorrow' : fmtIsoDate(date, true).split(' ')[0]}
            </h3>
            <div className="min-w-0 flex-1">
              {entries.map((e, i) => (
                <EntryRow key={i} e={e} today={today} />
              ))}
            </div>
          </div>
        ))}
      </Panel>
    </Section>
  )
}

const n = (v: number) => v.toLocaleString('en-GB')

/**
 * The library in a line of figures, worked out from the list Home already has.
 * What is wanted is the Wanted page's own count: a title's status says wanted
 * even when it is not monitored.
 */
export function Glance({ rows }: { rows: LibraryRow[] }) {
  const { can } = useMe()
  const missing = useQuery({ queryKey: ['wanted', 'count'], queryFn: () => api.get<{ titles: number }>('/wanted/count') })
  if (rows.length === 0) return null
  const films = rows.filter((r) => r.media_type === 'movie').length
  const series = rows.filter((r) => r.media_type === 'tv').length
  const episodes = rows.reduce((t, r) => t + (r.media_type === 'tv' ? r.episode_have : 0), 0)
  const size = rows.reduce((t, r) => t + r.size_bytes, 0)
  const wanted = missing.data?.titles ?? 0
  const facts = [
    films > 0 && { value: n(films), label: films === 1 ? 'film' : 'films', to: '/movies' },
    series > 0 && { value: n(series), label: 'series', to: '/tv' },
    episodes > 0 && { value: n(episodes), label: episodes === 1 ? 'episode' : 'episodes', to: '/tv' },
    size > 0 && { value: fmtBytes(size), label: 'in all' },
    wanted > 0 && { value: n(wanted), label: 'still wanted', to: can('editor') ? '/wanted' : undefined },
  ].filter((f) => !!f)
  return (
    <ul aria-label="Your library" className="mb-8 flex flex-wrap gap-x-6 gap-y-2 text-sm text-muted">
      {facts.map((f) => {
        const text = (
          <>
            <span className="text-base font-semibold text-ink tabular-nums">{f.value}</span> {f.label}
          </>
        )
        return (
          <li key={f.label}>
            {f.to ? (
              <Link to={f.to} className="hover:text-accent">
                {text}
              </Link>
            ) : (
              text
            )}
          </li>
        )
      })}
    </ul>
  )
}
