import { useMutation, useQuery } from '@tanstack/react-query'
import { CalendarDays, ChevronDown, ChevronLeft, ChevronRight, Copy, Rss } from 'lucide-react'
import { useEffect, useMemo, useState } from 'react'

import { api, errorMessage } from '@/lib/api'
import { copyText } from '@/lib/clipboard'
import { fmtIsoDate } from '@/lib/format'
import { useMedia, useRemembered, useRememberedSwitch } from '@/lib/page-state'
import { useMe } from '@/lib/session'
import { Button, cx, Empty, ErrorNote, IconButton, Input, PageHeader, Panel, Spinner, Tabs, Toggle } from '@/ui/kit'
import { Modal } from '@/ui/overlay'
import { notify } from '@/ui/toast'

import { Agenda, byDay, Chip, EntryRow, isoDay, states, type Entry } from './calendar/entries'

const months = ['January', 'February', 'March', 'April', 'May', 'June', 'July', 'August', 'September', 'October', 'November', 'December']
const weekdays = ['Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat', 'Sun']
// How many entries a day in the month grid shows before it says how many more there are.
const MOST = 4

const views = ['month', 'week', 'agenda'] as const
const types = ['all', 'movie', 'tv'] as const

const addDays = (d: Date, n: number) => new Date(d.getFullYear(), d.getMonth(), d.getDate() + n)
/** The Monday of the week a day is in. */
const monday = (d: Date) => addDays(d, -((d.getDay() + 6) % 7))

function daysBetween(from: Date, to: Date): Date[] {
  const out: Date[] = []
  for (let d = from; d <= to; d = addDays(d, 1)) out.push(d)
  return out
}

function weekName(from: Date, to: Date): string {
  const name = (d: Date, parts: 1 | 2 | 3) => [d.getDate(), months[d.getMonth()], d.getFullYear()].slice(0, parts).join(' ')
  return `${name(from, from.getFullYear() !== to.getFullYear() ? 3 : from.getMonth() !== to.getMonth() ? 2 : 1)} to ${name(to, 3)}`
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
              void copyText(shown).then((copied) => (copied ? notify.success('Address copied') : notify.error('Could not copy', 'Select the address and copy it by hand.')))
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

function MonthDialog({ at, onPick, onClose }: { at: Date; onPick: (d: Date) => void; onClose: () => void }) {
  const [year, setYear] = useState(at.getFullYear())
  return (
    <Modal open onClose={onClose} title="Go to a month">
      <div className="mb-4 flex items-center justify-center gap-1">
        <IconButton label="Previous year" onClick={() => setYear(year - 1)}>
          <ChevronLeft />
        </IconButton>
        <p className="min-w-20 text-center text-base font-semibold tabular-nums" aria-live="polite">
          {year}
        </p>
        <IconButton label="Next year" onClick={() => setYear(year + 1)}>
          <ChevronRight />
        </IconButton>
      </div>
      <div className="grid grid-cols-3 gap-2">
        {months.map((m, i) => {
          const on = year === at.getFullYear() && i === at.getMonth()
          return (
            <button
              key={m}
              type="button"
              aria-label={`${m} ${year}`}
              aria-current={on || undefined}
              data-autofocus={on || undefined}
              onClick={() => onPick(new Date(year, i, 1))}
              className={cx('h-10 rounded-xl text-sm font-medium', on ? 'bg-accent/14 text-accent' : 'hover:bg-ink/8')}
            >
              {m}
            </button>
          )
        })}
      </div>
    </Modal>
  )
}

function DayNumber({ d, today, faint }: { d: Date; today: string; faint?: boolean }) {
  return <p className={cx('mb-1 flex size-6 items-center justify-center rounded-full text-[12px] tabular-nums', isoDay(d) === today ? 'bg-accent font-semibold text-accent-ink' : faint ? 'text-muted/60' : 'text-muted')}>{d.getDate()}</p>
}

export function Calendar() {
  const { can } = useMe()
  const now = new Date()
  const today = isoDay(now)
  const [at, setAt] = useState(now)
  const [chosenView, setView] = useRemembered('marrow.calendar.view', views, 'month')
  const [type, setType] = useRemembered('marrow.calendar.type', types, 'all')
  const [monitored, setMonitored] = useRememberedSwitch('marrow.calendar.monitored', true)
  const [feed, setFeed] = useState(false)
  const [picking, setPicking] = useState(false)
  const [day, setDay] = useState<string | null>(null)
  // A grid needs room. A phone always gets the list.
  const wide = useMedia('(min-width: 48rem)')
  const view = wide ? chosenView : 'agenda'
  const year = at.getFullYear()
  const month = at.getMonth()

  // Whole weeks, Monday first, covering the month or just the one week.
  const from = isoDay(monday(view === 'week' ? at : new Date(year, month, 1)))
  const to = isoDay(addDays(monday(view === 'week' ? at : new Date(year, month + 1, 0)), 6))
  const days = useMemo(() => daysBetween(new Date(`${from}T00:00`), new Date(`${to}T00:00`)), [from, to])
  const q = useQuery({ queryKey: ['calendar', from, to, monitored], queryFn: () => api.get<Entry[]>(`/calendar?from=${from}&to=${to}${monitored ? '&monitored=1' : ''}`), placeholderData: (prev) => prev })
  const list = useMemo(() => (q.data ?? []).filter((e) => type === 'all' || e.media_type === type), [q.data, type])
  const on = useMemo(() => byDay(list), [list])
  const inMonth = list.filter((e) => e.date.startsWith(isoDay(at).slice(0, 7)))
  const span = view === 'week' ? 'week' : 'month'
  const step = (n: number) => setAt(view === 'week' ? addDays(at, 7 * n) : new Date(year, month + n, 1))

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if ((e.key !== 'ArrowLeft' && e.key !== 'ArrowRight') || e.altKey || e.ctrlKey || e.metaKey || e.shiftKey || e.defaultPrevented) return
      // Those keys already mean something in a field, a set of choices or a dialog.
      if ((e.target as HTMLElement | null)?.closest?.('input,select,textarea,[contenteditable],[role=radiogroup]') || document.querySelector('[role=dialog]')) return
      step(e.key === 'ArrowLeft' ? -1 : 1)
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  })

  const nothing = type === 'movie' ? 'No films' : type === 'tv' ? 'No episodes' : 'Nothing'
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
      <div className="mb-4 flex flex-wrap items-center gap-x-4 gap-y-3">
        <div className="flex items-center gap-1">
          <IconButton label={`Previous ${span}`} onClick={() => step(-1)}>
            <ChevronLeft />
          </IconButton>
          <h2 className="min-w-44 text-center text-base font-semibold" aria-live="polite">
            <button type="button" title="Go to a month" onClick={() => setPicking(true)} className="inline-flex items-center gap-1 rounded-full px-3 py-1 hover:bg-ink/8">
              {view === 'week' ? weekName(days[0], days[6]) : `${months[month]} ${year}`}
              <ChevronDown className="size-4 text-muted" aria-hidden />
            </button>
          </h2>
          <IconButton label={`Next ${span}`} onClick={() => step(1)}>
            <ChevronRight />
          </IconButton>
          <Button size="sm" variant="quiet" onClick={() => setAt(now)}>
            Today
          </Button>
          <span className="size-4">{q.isFetching && <Spinner className="size-4" />}</span>
        </div>
        <div className="flex flex-wrap items-center gap-x-4 gap-y-3 md:ml-auto">
          {wide && (
            <Tabs
              label="View"
              value={chosenView}
              onChange={setView}
              options={[
                { value: 'month', label: 'Month' },
                { value: 'week', label: 'Week' },
                { value: 'agenda', label: 'List' },
              ]}
            />
          )}
          <Tabs
            label="Show"
            value={type}
            onChange={setType}
            options={[
              { value: 'all', label: 'Both' },
              { value: 'movie', label: 'Films' },
              { value: 'tv', label: 'Series' },
            ]}
          />
          <Toggle label="Monitored only" checked={monitored} onChange={setMonitored} />
        </div>
      </div>
      {q.error ? (
        <ErrorNote>{errorMessage(q.error)}</ErrorNote>
      ) : (
        <>
          {view === 'agenda' ? (
            inMonth.length > 0 ? (
              <Agenda list={inMonth} today={today} />
            ) : (
              !q.isLoading && <Empty icon={<CalendarDays />} title={`${nothing} this month`} />
            )
          ) : (
            <>
              <Panel className="overflow-hidden">
                <div className="grid grid-cols-7 border-b border-line text-center text-[12px] font-semibold text-muted">
                  {weekdays.map((d) => (
                    <div key={d} className="py-2">
                      {d}
                    </div>
                  ))}
                </div>
                <div className="grid grid-cols-7">
                  {days.map((d, i) => {
                    const key = isoDay(d)
                    const entries = on.get(key) ?? []
                    const other = view === 'month' && d.getMonth() !== month
                    const shown = view === 'week' ? entries : entries.slice(0, MOST)
                    return (
                      <div key={key} className={cx('min-w-0 border-line p-1.5', view === 'week' ? 'min-h-72' : 'min-h-28', i % 7 !== 6 && 'border-r', i < days.length - 7 && 'border-b', other && 'bg-ink/3')}>
                        <DayNumber d={d} today={today} faint={other} />
                        <div className="flex flex-col gap-1">
                          {shown.map((e, j) => (
                            <Chip key={j} e={e} today={today} tall={view === 'week'} />
                          ))}
                          {entries.length > shown.length && (
                            <button type="button" aria-label={`See all ${entries.length} on ${fmtIsoDate(key)}`} onClick={() => setDay(key)} className="rounded-md px-1.5 text-left text-[11.5px] text-muted hover:bg-ink/8 hover:text-ink">
                              and {entries.length - shown.length} more
                            </button>
                          )}
                        </div>
                      </div>
                    )
                  })}
                </div>
              </Panel>
              {q.data && list.length === 0 && <p className="mt-4 text-center text-sm text-muted">{nothing} airing or coming out {view === 'week' ? 'this week' : 'in these weeks'}.</p>}
            </>
          )}
          <ul aria-label="What the colours mean" className="mt-4 flex flex-wrap gap-x-4 gap-y-1 text-[12px] text-muted">
            {[states.here, states.downloading, states.missing, states.coming].map((s) => (
              <li key={s.label} className="inline-flex items-center gap-1.5">
                <span className={cx('flex size-5 items-center justify-center rounded-md', s.tone)}>
                  <s.icon className="size-3" aria-hidden />
                </span>
                {s.label}
              </li>
            ))}
          </ul>
        </>
      )}
      {feed && <FeedDialog onClose={() => setFeed(false)} />}
      {picking && (
        <MonthDialog
          at={at}
          onClose={() => setPicking(false)}
          onPick={(d) => {
            // This month opens on today, so the week view lands on this week.
            setAt(isoDay(d).slice(0, 7) === today.slice(0, 7) ? now : d)
            setPicking(false)
          }}
        />
      )}
      <Modal open={day !== null} onClose={() => setDay(null)} title={fmtIsoDate(day, true)}>
        <div className="-mx-2">
          {(day ? (on.get(day) ?? []) : []).map((e, i) => (
            <EntryRow key={i} e={e} today={today} />
          ))}
        </div>
      </Modal>
    </div>
  )
}
