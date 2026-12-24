// One thing on the calendar, drawn as a chip in the grid or a row in a list.
// Its state always has an icon and words, never colour alone.

import { CalendarClock, CircleAlert, CircleCheck, CircleDashed, Download, type LucideIcon } from 'lucide-react'
import { useState } from 'react'
import { createPortal } from 'react-dom'
import { Link } from 'react-router'

import { fmtIsoDate, pad2 } from '@/lib/format'
import { cx, Panel } from '@/ui/kit'

export type Entry = { date: string; kind: 'episode' | 'cinema' | 'digital' | 'physical'; item_id: number; media_type: string; title: string; season?: number; episode?: number; episode_title?: string; status: string; monitored: boolean }

const kindLabel: Record<string, string> = { cinema: 'In cinemas', digital: 'Digital', physical: 'Disc' }

export const isoDay = (d: Date) => `${d.getFullYear()}-${pad2(d.getMonth() + 1)}-${pad2(d.getDate())}`

type State = 'here' | 'downloading' | 'missing' | 'coming' | 'cinema'

export const states: Record<State, { label: string; icon: LucideIcon; tone: string }> = {
  here: { label: 'In the library', icon: CircleCheck, tone: 'bg-good/14 text-good' },
  downloading: { label: 'Downloading', icon: Download, tone: 'bg-accent/14 text-accent' },
  missing: { label: 'Out, not here yet', icon: CircleAlert, tone: 'bg-warn/14 text-warn' },
  coming: { label: 'Still to come', icon: CalendarClock, tone: 'bg-ink/8 text-muted' },
  // Showing in cinemas does not mean there is anything to fetch yet.
  cinema: { label: 'Not here yet', icon: CircleDashed, tone: 'bg-ink/8 text-muted' },
}

function stateOf(e: Entry, today: string) {
  if (e.status === 'available') return states.here
  if (e.status === 'downloading') return states.downloading
  if (e.date > today) return states.coming
  return e.kind === 'cinema' ? states.cinema : states.missing
}

const code = (e: Entry) => (e.kind === 'episode' ? `${e.season}x${pad2(e.episode ?? 0)}` : '')
const name = (e: Entry) => [e.title, code(e)].filter(Boolean).join(' ')
const detail = (e: Entry) => (e.kind === 'episode' ? e.episode_title : kindLabel[e.kind])
const said = (e: Entry, today: string) => stateOf(e, today).label + (e.monitored ? '' : ', not monitored')

/** `tall` puts the episode's title on a second line, where there is room for it. */
export function Chip({ e, today, tall }: { e: Entry; today: string; tall?: boolean }) {
  const [at, setAt] = useState<{ x: number; y: number } | null>(null)
  const s = stateOf(e, today)
  const show = (el: HTMLElement) => {
    const r = el.getBoundingClientRect()
    // Kept clear of the edges of the window, where half of it would be lost.
    setAt({ x: Math.min(Math.max(r.left + r.width / 2, 150), window.innerWidth - 150), y: r.top })
  }
  const hide = () => setAt(null)
  return (
    <>
      <Link
        to={`/library/${e.item_id}`}
        aria-label={[name(e), detail(e), said(e, today)].filter(Boolean).join(', ')}
        onMouseEnter={(ev) => show(ev.currentTarget)}
        onMouseLeave={hide}
        onFocus={(ev) => show(ev.currentTarget)}
        onBlur={hide}
        className={cx('block rounded-md px-1.5 text-[11.5px] font-medium hover:brightness-110', tall ? 'py-1' : 'py-0.5', s.tone, !e.monitored && 'opacity-60')}
      >
        <span className="flex items-center gap-1">
          <s.icon className="size-3 shrink-0" aria-hidden />
          <span className="truncate">
            {name(e)}
            {!tall && e.kind !== 'episode' && <span className="font-normal opacity-80"> · {kindLabel[e.kind]}</span>}
          </span>
        </span>
        {tall && detail(e) && <span className="block truncate pl-4 font-normal opacity-80">{detail(e)}</span>}
      </Link>
      {at &&
        createPortal(
          // The link's own name says all of this, so a screen reader is spared it twice.
          <span aria-hidden style={{ left: at.x, top: at.y - 6 }} className="pointer-events-none fixed z-[70] block max-w-72 -translate-x-1/2 -translate-y-full rounded-xl border border-line bg-surface px-3 py-2 text-xs text-ink shadow-lg">
            <span className="block font-semibold">{name(e)}</span>
            {detail(e) && <span className="block">{detail(e)}</span>}
            <span className="mt-0.5 block text-muted">{said(e, today)}</span>
          </span>,
          document.body,
        )}
    </>
  )
}

export function EntryRow({ e, today }: { e: Entry; today: string }) {
  const s = stateOf(e, today)
  return (
    <Link to={`/library/${e.item_id}`} className="flex items-center gap-3 rounded-xl px-2 py-1.5 hover:bg-ink/6">
      <span className={cx('flex size-7 shrink-0 items-center justify-center rounded-full', s.tone)}>
        <s.icon className="size-4" aria-hidden />
      </span>
      <span className={cx('min-w-0 flex-1', !e.monitored && 'opacity-60')}>
        <span className="block truncate text-sm font-medium">{e.title}</span>
        <span className="block truncate text-xs text-muted">{[code(e), detail(e)].filter(Boolean).join(' · ')}</span>
      </span>
      <span className="shrink-0 text-xs text-muted">{said(e, today)}</span>
    </Link>
  )
}

export const byDay = (list: Entry[]) => {
  const days = new Map<string, Entry[]>()
  for (const e of list) days.set(e.date, [...(days.get(e.date) ?? []), e])
  return days
}

/** The days that have something on them, one under another. */
export function Agenda({ list, today }: { list: Entry[]; today: string }) {
  return (
    <div className="flex flex-col gap-3">
      {[...byDay(list)].map(([date, entries]) => (
        <Panel key={date} className="p-3">
          <h3 className={cx('mb-1 px-2 text-[13px] font-semibold', date === today && 'text-accent')}>
            {fmtIsoDate(date, true)}
            {date === today && ' (today)'}
          </h3>
          {entries.map((e, i) => (
            <EntryRow key={i} e={e} today={today} />
          ))}
        </Panel>
      ))}
    </div>
  )
}
