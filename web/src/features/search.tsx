// Search controls on a title's page: an automatic search that grabs the best
// release, and an interactive one that shows every candidate with the reason
// it was or was not chosen.

import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { ChevronDown, Download, ListFilter, Search, ShieldAlert } from 'lucide-react'
import { Fragment, useCallback, useId, useState, type ReactNode } from 'react'
import { createPortal } from 'react-dom'

import { api, errorMessage } from '@/lib/api'
import { fmtBytes } from '@/lib/format'
import { useTopic } from '@/lib/live'
import { useMe } from '@/lib/session'
import { sourceNames, type Candidate, type ItemDetail } from '@/lib/types'
import { HistoryTable } from '@/pages/Activity'
import { itemSlots } from '@/pages/Item'
import { downloadsByEpisode, useDownloads } from '@/pages/title/downloads'
import { missingEpisodes } from '@/pages/title/facts'
import { Badge, Button, Empty, ErrorNote, IconButton, Note, Section, Spinner, cx } from '@/ui/kit'
import { Modal } from '@/ui/overlay'
import { notify } from '@/ui/toast'

type Scope = { season?: number; episode?: number; label: string }
type Outcome = { grabbed: string[]; warnings: string[]; note?: string; started?: boolean }

function age(published: string) {
  const t = Date.parse(published)
  if (!t || t < 0) return ''
  const hours = (Date.now() - t) / 3600000
  if (hours < 1) return 'under an hour'
  if (hours < 48) return `${Math.round(hours)} h`
  const days = hours / 24
  return days < 60 ? `${Math.round(days)} d` : days < 730 ? `${Math.round(days / 30)} mo` : `${Math.round(days / 365)} y`
}

function quality(c: Candidate) {
  const p = c.parsed
  return [p.resolution ? `${p.resolution}p` : '', p.source ? (sourceNames[p.source] ?? p.source) : '', p.codec?.toUpperCase(), p.hdr?.toUpperCase(), p.audio?.toUpperCase()].filter(Boolean).join(' · ')
}

function Releases({ id, scope, onGrabbed }: { id: number; scope: Scope; onGrabbed: () => void }) {
  const params = new URLSearchParams()
  if (scope.season != null) params.set('season', String(scope.season))
  if (scope.episode != null) params.set('episode', String(scope.episode))
  const q = useQuery({
    queryKey: ['releases', id, scope.season ?? null, scope.episode ?? null],
    queryFn: () => api.get<{ candidates: Candidate[]; warnings: string[] }>(`/library/${id}/releases?${params}`),
    staleTime: 5 * 60 * 1000,
    retry: false,
  })
  const [open, setOpen] = useState<string | null>(null)
  const grab = useMutation({
    mutationFn: (c: Candidate) => api.post(`/library/${id}/grab`, { token: c.token }),
    onSuccess: (_d, c) => (notify.success('Sent to the download client', c.title), onGrabbed()),
    onError: (e) => notify.error('Could not grab that release', errorMessage(e)),
  })
  if (q.isLoading)
    return (
      <div className="flex flex-col items-center gap-3 p-10 text-sm text-muted">
        <Spinner />
        Asking your indexers...
      </div>
    )
  if (q.error) return <ErrorNote>{errorMessage(q.error)}</ErrorNote>
  const list = q.data?.candidates ?? []
  return (
    <div className="flex flex-col gap-3">
      {q.data?.warnings.map((w) => (
        <Note key={w} tone="warn">
          {w}
        </Note>
      ))}
      {list.length === 0 ? (
        <Empty icon={<Search />} title="No matching releases">
          Your indexers returned nothing for this title. Marrow keeps looking on its own.
        </Empty>
      ) : (
        <div className="overflow-x-auto">
          <table className="data">
            <thead>
              <tr>
                <th>Release</th>
                <th>Size</th>
                <th title="Seeders / leechers">Peers</th>
                <th>Age</th>
                <th>Verdict</th>
                <th className="pinned-end" />
              </tr>
            </thead>
            <tbody>
              {list.map((c) => {
                const d = c.decision
                const expanded = open === c.token
                return (
                  <Fragment key={c.token}>
                    <tr className={cx(!d.accepted && 'opacity-75')}>
                      <td className="w-full max-w-0 min-w-56">
                        <p className="truncate font-mono text-xs" title={c.title}>
                          {c.title}
                        </p>
                        <p className="mt-0.5 text-xs text-muted">{[c.indexer, quality(c)].filter(Boolean).join(' · ')}</p>
                      </td>
                      <td className="whitespace-nowrap tabular-nums">{fmtBytes(c.size_bytes)}</td>
                      <td className="whitespace-nowrap tabular-nums">
                        {c.protocol === 'usenet' ? (
                          'Usenet'
                        ) : c.seeders == null ? (
                          ''
                        ) : (
                          <Hint lines={peersHint(c.seeders, c.leechers)}>
                            <span className="text-good">{c.seeders}</span>
                            <span className="text-muted"> / </span>
                            <span className={c.leechers != null && c.leechers > c.seeders * 2 ? 'text-warn' : undefined}>{c.leechers ?? '?'}</span>
                          </Hint>
                        )}
                      </td>
                      <td className="whitespace-nowrap text-muted">{age(c.published)}</td>
                      <td className="max-w-xs whitespace-nowrap">
                        {d.accepted ? (
                          <Badge tone="good">Acceptable · {d.score.toLocaleString('en-GB')}</Badge>
                        ) : (
                          <span className="inline-flex items-start gap-1.5 text-xs whitespace-normal text-warn">
                            <ShieldAlert className="mt-px size-3.5 shrink-0" />
                            {d.rejections?.[0] ?? 'Rejected'}
                            {(d.rejections?.length ?? 0) > 1 ? ` (+${d.rejections!.length - 1} more)` : ''}
                          </span>
                        )}
                      </td>
                      <td className="pinned-end">
                        <div className="flex items-center justify-end gap-1">
                          <IconButton label={expanded ? 'Hide the scoring' : 'Show the scoring'} aria-expanded={expanded} onClick={() => setOpen(expanded ? null : c.token)}>
                            <ChevronDown className={cx('transition-transform', expanded && 'rotate-180')} />
                          </IconButton>
                          <IconButton label={d.accepted ? 'Grab this release' : 'Grab this release anyway'} disabled={grab.isPending} onClick={() => grab.mutate(c)}>
                            <Download />
                          </IconButton>
                        </div>
                      </td>
                    </tr>
                    {expanded && (
                      <tr>
                        <td colSpan={6} className="bg-ink/4">
                          <div className="grid gap-4 py-1 text-xs sm:grid-cols-2">
                            <div>
                              <p className="mb-1 font-semibold">Score</p>
                              {d.breakdown?.length ? (
                                <ul className="flex flex-col gap-0.5">
                                  {d.breakdown.map((b) => (
                                    <li key={b.label} className="flex justify-between gap-4">
                                      <span className="text-muted">{b.label}</span>
                                      <span className="tabular-nums">{b.points > 0 ? `+${b.points.toLocaleString('en-GB')}` : b.points.toLocaleString('en-GB')}</span>
                                    </li>
                                  ))}
                                </ul>
                              ) : (
                                <p className="text-muted">Not scored.</p>
                              )}
                              {d.max_bytes > 0 && <p className="mt-2 text-muted">Size limit for this runtime: {fmtBytes(d.max_bytes)}</p>}
                            </div>
                            <div>
                              <p className="mb-1 font-semibold">{d.accepted ? 'No objections' : 'Why it was rejected'}</p>
                              <ul className="flex list-disc flex-col gap-0.5 pl-4 text-muted">
                                {d.rejections?.map((r) => (
                                  <li key={r}>{r}</li>
                                ))}
                              </ul>
                              {c.info_url && (
                                <a href={c.info_url} target="_blank" rel="noreferrer noopener" className="mt-2 inline-block text-accent hover:underline">
                                  Open on {c.indexer}
                                </a>
                              )}
                            </div>
                          </div>
                        </td>
                      </tr>
                    )}
                  </Fragment>
                )
              })}
            </tbody>
          </table>
        </div>
      )}
    </div>
  )
}

/** What the two peer numbers mean, one line each, for the hover. */
function peersHint(seeders: number, leechers: number | null | undefined): string[] {
  const s = `${seeders.toLocaleString('en-GB')} ${seeders === 1 ? 'seeder' : 'seeders'} (have the whole file)`
  if (leechers == null) return [s, 'Leechers not reported']
  const l = `${leechers.toLocaleString('en-GB')} ${leechers === 1 ? 'leecher' : 'leechers'} (still downloading)`
  return leechers > seeders * 2 ? [s, l, 'More than two leechers a seeder: likely to be slow'] : [s, l]
}

/** Text that appears straight away above whatever is hovered or focused. */
function Hint({ lines, children }: { lines: string[]; children: ReactNode }) {
  const [at, setAt] = useState<{ x: number; y: number } | null>(null)
  const show = (el: HTMLElement) => {
    const r = el.getBoundingClientRect()
    setAt({ x: r.left + r.width / 2, y: r.top })
  }
  return (
    <span tabIndex={0} aria-label={lines.join('. ')} className="rounded outline-none focus-visible:ring-2 focus-visible:ring-accent" onMouseEnter={(e) => show(e.currentTarget)} onMouseLeave={() => setAt(null)} onFocus={(e) => show(e.currentTarget)} onBlur={() => setAt(null)}>
      {children}
      {at &&
        createPortal(
          <span role="tooltip" style={{ left: at.x, top: at.y - 8 }} className="pointer-events-none fixed z-[70] -translate-x-1/2 -translate-y-full rounded-xl border border-line bg-surface px-3 py-2 text-xs whitespace-nowrap text-ink shadow-lg">
            {lines.map((l) => (
              <span key={l} className="block">
                {l}
              </span>
            ))}
          </span>,
          document.body,
        )}
    </span>
  )
}

function useAutoSearch(id: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (upgrades: boolean) => api.post<Outcome>(`/library/${id}/search`, { upgrades }),
    onSuccess: (o) => {
      void qc.invalidateQueries({ queryKey: ['item', id] })
      if (o.started) notify.info('Searching', 'This can take a few minutes for a whole series. Grabs appear in Activity.')
      else if (o.grabbed.length) notify.success('Release grabbed', o.grabbed[0])
      else notify.info('Nothing grabbed', o.note || 'No acceptable release was found.')
      o.warnings?.slice(0, 2).forEach((w) => notify.error('Indexer problem', w))
    },
    onError: (e) => notify.error('Search failed', errorMessage(e)),
  })
}

function SearchModal({ id, scope, onClose }: { id: number; scope: Scope | null; onClose: () => void }) {
  const qc = useQueryClient()
  return (
    <Modal open={scope !== null} onClose={onClose} widest title="Choose a release" description={scope?.label}>
      {scope && (
        <Releases
          id={id}
          scope={scope}
          onGrabbed={() => {
            void qc.invalidateQueries({ queryKey: ['item', id] })
            void qc.invalidateQueries({ queryKey: ['queue'] })
            onClose()
          }}
        />
      )}
    </Modal>
  )
}

function ItemActions({ d }: { d: ItemDetail }) {
  const { can } = useMe()
  const [scope, setScope] = useState<Scope | null>(null)
  const id = d.item.id
  const auto = useAutoSearch(id)
  const downloads = useDownloads(id)
  const qc = useQueryClient()
  // A series is searched in the background and says so when it has finished: "Last searched" has moved on.
  useTopic(
    'notify',
    useCallback((n: unknown) => void ((n as { fields?: { item?: number } } | null)?.fields?.item === id && qc.invalidateQueries({ queryKey: ['item', id], exact: true })), [id, qc]),
  )
  if (!can('editor')) return null
  // A search fetches what is missing, and only looks for upgrades when nothing is.
  const tv = d.item.media_type === 'tv'
  // One that needs a look does not count as on its way: the search goes past it.
  const coming = new Set(downloadsByEpisode(downloads?.filter((q) => q.status !== 'quarantined'), d).keys())
  const missing = tv ? missingEpisodes(d, coming).length : 0
  const upgrades = tv ? missing === 0 : d.item.status === 'available'
  const label = !tv ? (upgrades ? 'Search for an upgrade' : 'Search') : upgrades ? 'Search for upgrades' : `Search for ${missing} missing ${missing === 1 ? 'episode' : 'episodes'}`
  return (
    <>
      {(!tv || missing > 0 || d.files.length > 0) && (
        <Button variant="glass" size="sm" icon={<Search />} title={tv && !upgrades ? 'Monitored episodes that have aired and are not here yet' : undefined} loading={auto.isPending} onClick={() => auto.mutate(upgrades)}>
          {label}
        </Button>
      )}
      {d.item.media_type === 'movie' && (
        <Button variant="glass" size="sm" icon={<ListFilter />} onClick={() => setScope({ label: d.item.title })}>
          Choose a release
        </Button>
      )}
      <SearchModal id={d.item.id} scope={scope} onClose={() => setScope(null)} />
    </>
  )
}

function ScopedSearch({ d, scope, label }: { d: ItemDetail; scope: Scope; label: string }) {
  const { can } = useMe()
  const [open, setOpen] = useState<Scope | null>(null)
  if (!can('editor')) return null
  return (
    <>
      <IconButton label={label} onClick={() => setOpen(scope)}>
        <ListFilter />
      </IconButton>
      <SearchModal id={d.item.id} scope={open} onClose={() => setOpen(null)} />
    </>
  )
}

const prev = { ...itemSlots }
itemSlots.actions = (d) => (
  <>
    {prev.actions?.(d)}
    <ItemActions d={d} />
  </>
)
itemSlots.seasonActions = (d, s) => (
  <>
    {prev.seasonActions?.(d, s)}
    {s.season_number > 0 && <ScopedSearch d={d} scope={{ season: s.season_number, label: `${d.item.title} · Season ${s.season_number}` }} label={`Choose a release for season ${s.season_number}`} />}
  </>
)
itemSlots.episodeActions = (d, e) => (
  <>
    {prev.episodeActions?.(d, e)}
    <ScopedSearch d={d} scope={{ season: e.season_number, episode: e.episode_number, label: `${d.item.title} · S${String(e.season_number).padStart(2, '0')}E${String(e.episode_number).padStart(2, '0')}` }} label={`Choose a release for episode ${e.episode_number}`} />
  </>
)

const SHORT_HISTORY = 5
const COUNTED = 50 // the most the title's own details hold

function ItemHistory({ d }: { d: ItemDetail }) {
  const { can } = useMe()
  const [open, setOpen] = useState(false)
  const tableId = useId()
  if (!can('editor')) return null
  const n = d.history.length
  if (n === 0) return null
  const long = n > SHORT_HISTORY
  return (
    <Section
      title="History"
      actions={
        long && (
          <Button variant="quiet" size="sm" className="-my-1.5 -mr-3.5" icon={<ChevronDown className={cx('transition-transform', open && 'rotate-180')} />} iconPosition="end" aria-expanded={open} aria-controls={open ? tableId : undefined} onClick={() => setOpen(!open)}>
            {open ? 'Hide' : `Show ${n >= COUNTED ? `${COUNTED} or more` : n} events`}
          </Button>
        )
      }
    >
      {(open || !long) && (
        <div id={tableId}>
          <HistoryTable item={d.item.id} />
        </div>
      )}
    </Section>
  )
}
itemSlots.below = (d) => (
  <>
    {prev.below?.(d)}
    <ItemHistory d={d} />
  </>
)
