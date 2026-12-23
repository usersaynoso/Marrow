import { useMutation, useQuery } from '@tanstack/react-query'
import { CalendarDays, ChevronLeft, ChevronRight, Copy, Rss } from 'lucide-react'
import { useMemo, useState } from 'react'
import { Link } from 'react-router'

import { api, errorMessage } from '@/lib/api'
import { fmtIsoDate, pad2 } from '@/lib/format'
import { useMe } from '@/lib/session'
import { Button, cx, Empty, ErrorNote, IconButton, Input, PageHeader, Panel, Spinner, Toggle } from '@/ui/kit'
import { Modal } from '@/ui/overlay'
import { notify } from '@/ui/toast'

type Entry = { date: string; kind: 'episode' | 'cinema' | 'digital' | 'physical'; item_id: number; media_type: string; title: string; season?: number; episode?: number; episode_title?: string; status: string; monitored: boolean }

const months = ['January', 'February', 'March', 'April', 'May', 'June', 'July', 'August', 'September', 'October', 'November', 'December']
const weekdays = ['Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat', 'Sun']
const kindLabel: Record<string, string> = { cinema: 'In cinemas', digital: 'Digital', physical: 'Disc' }
const iso = (d: Date) => `${d.getFullYear()}-${pad2(d.getMonth() + 1)}-${pad2(d.getDate())}`

function tone(e: Entry, today: string): string {
  if (e.status === 'available') return 'bg-good/14 text-good'
  if (e.status === 'downloading') return 'bg-accent/14 text-accent'
  if (e.date > today || e.kind === 'cinema') return 'bg-ink/8 text-muted'
  return 'bg-warn/14 text-warn'
}

function label(e: Entry): string {
  return e.kind === 'episode' ? `${e.title} ${e.season}x${pad2(e.episode ?? 0)}` : e.title
}

function Chip({ e, today }: { e: Entry; today: string }) {
  const detail = e.kind === 'episode' ? e.episode_title : kindLabel[e.kind]
  return (
    <Link to={`/library/${e.item_id}`} title={`${label(e)}${detail ? ` - ${detail}` : ''}`} className={cx('block truncate rounded-md px-1.5 py-0.5 text-[11.5px] font-medium hover:brightness-110', tone(e, today), !e.monitored && 'opacity-60')}>
      {label(e)}
      {e.kind !== 'episode' && <span className="font-normal opacity-80"> · {kindLabel[e.kind]}</span>}
    </Link>
  )
}

function FeedDialog({ onClose }: { onClose: () => void }) {
  const { can } = useMe()
  const q = useQuery({ queryKey: ['calendar-feed'], queryFn: () => api.get<{ url: string }>('/calendar/feed') })
  const [url, setUrl] = useState('')
  const reset = useMutation({
    mutationFn: () => api.post<{ url: string }>('/calendar/feed/reset'),
    onSuccess: (d) => (setUrl(d.url), notify.success('New address made', 'The old one has stopped working.')),
    onError: (e) => notify.error(errorMessage(e)),
  })
  const shown = url || q.data?.url || ''
  return (
    <Modal
      open
      onClose={onClose}
      title="Subscribe in a calendar app"
      description="Add this address to Apple Calendar, Google Calendar or Outlook as a subscribed calendar. It shows monitored titles for the next six months."
      footer={
        <>
          {can('admin') && (
            <Button variant="quiet" loading={reset.isPending} onClick={() => reset.mutate()}>
              Make a new address
            </Button>
          )}
          <Button
            variant="primary"
            icon={<Copy />}
            disabled={!shown}
            onClick={() =>
              void navigator.clipboard.writeText(shown).then(
                () => notify.success('Address copied'),
                () => notify.error('Could not copy', 'Select the address and copy it by hand.'),
              )
            }
          >
            Copy address
          </Button>
        </>
      }
    >
      {q.error ? <ErrorNote>{errorMessage(q.error)}</ErrorNote> : <Input readOnly value={shown} onFocus={(e) => e.target.select()} aria-label="Calendar address" className="font-mono text-[12.5px]" />}
      <p className="mt-3 text-[13px] text-muted">Anyone with this address can see what is coming up, without signing in. It shows titles and dates only. If it gets out, an admin can make a new one.</p>
    </Modal>
  )
}

export function Calendar() {
  const { can } = useMe()
  const now = new Date()
  const today = iso(now)
  const [month, setMonth] = useState(() => new Date(now.getFullYear(), now.getMonth(), 1))
  const [monitored, setMonitored] = useState(true)
  const [feed, setFeed] = useState(false)

  // Whole weeks, Monday first, covering the month.
  const days = useMemo(() => {
    const start = new Date(month)
    start.setDate(1 - ((month.getDay() + 6) % 7))
    const end = new Date(month.getFullYear(), month.getMonth() + 1, 0)
    end.setDate(end.getDate() + ((7 - end.getDay()) % 7))
    const out: Date[] = []
    for (const d = new Date(start); d <= end; d.setDate(d.getDate() + 1)) out.push(new Date(d))
    return out
  }, [month])
  const from = iso(days[0])
  const to = iso(days[days.length - 1])
  const q = useQuery({ queryKey: ['calendar', from, to, monitored], queryFn: () => api.get<Entry[]>(`/calendar?from=${from}&to=${to}${monitored ? '&monitored=1' : ''}`), placeholderData: (prev) => prev })
  const byDay = useMemo(() => {
    const m = new Map<string, Entry[]>()
    for (const e of q.data ?? []) m.set(e.date, [...(m.get(e.date) ?? []), e])
    return m
  }, [q.data])
  const step = (n: number) => setMonth(new Date(month.getFullYear(), month.getMonth() + n, 1))
  const inMonth = (q.data ?? []).filter((e) => Number(e.date.slice(5, 7)) === month.getMonth() + 1)

  return (
    <div>
      <PageHeader
        title="Calendar"
        subtitle="Episodes airing and films being released."
        actions={
          can('editor') && (
            <Button icon={<Rss />} onClick={() => setFeed(true)}>
              Subscribe
            </Button>
          )
        }
      />
      <div className="mb-4 flex flex-wrap items-center gap-3">
        <div className="flex items-center gap-1">
          <IconButton label="Previous month" onClick={() => step(-1)}>
            <ChevronLeft />
          </IconButton>
          <h2 className="min-w-40 text-center text-base font-semibold" aria-live="polite">
            {months[month.getMonth()]} {month.getFullYear()}
          </h2>
          <IconButton label="Next month" onClick={() => step(1)}>
            <ChevronRight />
          </IconButton>
        </div>
        <Button size="sm" variant="quiet" onClick={() => setMonth(new Date(now.getFullYear(), now.getMonth(), 1))}>
          Today
        </Button>
        {q.isFetching && <Spinner className="size-4" />}
        <div className="ml-auto">
          <Toggle label="Monitored only" checked={monitored} onChange={setMonitored} />
        </div>
      </div>
      {q.error ? (
        <ErrorNote>{errorMessage(q.error)}</ErrorNote>
      ) : (
        <>
          {/* A month grid where there is room for one. */}
          <Panel className="hidden overflow-hidden md:block">
            <div className="grid grid-cols-7 border-b border-line text-center text-[12px] font-semibold text-muted">
              {weekdays.map((d) => (
                <div key={d} className="py-2">
                  {d}
                </div>
              ))}
            </div>
            <div className="grid grid-cols-7">
              {days.map((d, i) => {
                const key = iso(d)
                const list = byDay.get(key) ?? []
                const other = d.getMonth() !== month.getMonth()
                return (
                  <div key={key} className={cx('min-h-28 min-w-0 border-line p-1.5', i % 7 !== 6 && 'border-r', i < days.length - 7 && 'border-b', other && 'bg-ink/3')}>
                    <p className={cx('mb-1 flex size-6 items-center justify-center rounded-full text-[12px] tabular-nums', key === today ? 'bg-accent font-semibold text-accent-ink' : other ? 'text-muted/60' : 'text-muted')}>{d.getDate()}</p>
                    <div className="flex flex-col gap-1">
                      {list.slice(0, 4).map((e, j) => (
                        <Chip key={j} e={e} today={today} />
                      ))}
                      {list.length > 4 && <p className="px-1.5 text-[11.5px] text-muted">and {list.length - 4} more</p>}
                    </div>
                  </div>
                )
              })}
            </div>
          </Panel>
          {/* An agenda on small screens. */}
          <div className="md:hidden">
            {inMonth.length === 0 ? (
              <Empty icon={<CalendarDays />} title="Nothing this month" />
            ) : (
              <div className="flex flex-col gap-3">
                {[...new Set(inMonth.map((e) => e.date))].map((date) => (
                  <Panel key={date} className="p-3">
                    <p className={cx('mb-2 text-[13px] font-semibold', date === today && 'text-accent')}>{fmtIsoDate(date, true)}</p>
                    <div className="flex flex-col gap-1.5">
                      {(byDay.get(date) ?? []).map((e, j) => (
                        <Chip key={j} e={e} today={today} />
                      ))}
                    </div>
                  </Panel>
                ))}
              </div>
            )}
          </div>
          {q.data && q.data.length === 0 && <p className="mt-4 hidden text-center text-sm text-muted md:block">Nothing airing or coming out in these weeks.</p>}
          <div className="mt-4 flex flex-wrap gap-x-4 gap-y-1 text-[12px] text-muted">
            <span className="inline-flex items-center gap-1.5">
              <i className="size-2.5 rounded-full bg-good" /> In the library
            </span>
            <span className="inline-flex items-center gap-1.5">
              <i className="size-2.5 rounded-full bg-accent" /> Downloading
            </span>
            <span className="inline-flex items-center gap-1.5">
              <i className="size-2.5 rounded-full bg-warn" /> Out, not here yet
            </span>
            <span className="inline-flex items-center gap-1.5">
              <i className="size-2.5 rounded-full bg-ink/30" /> Still to come
            </span>
          </div>
        </>
      )}
      {feed && <FeedDialog onClose={() => setFeed(false)} />}
    </div>
  )
}
