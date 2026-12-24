import { useInfiniteQuery, useMutation, useQueryClient } from '@tanstack/react-query'
import { BookmarkX, ChevronDown, PartyPopper, Search } from 'lucide-react'
import { Fragment, useEffect, useState } from 'react'
import { Link } from 'react-router'

import { api, errorMessage } from '@/lib/api'
import { fmtAgo, fmtIsoDate, pad2 } from '@/lib/format'
import { useUrlChoices, useUrlText } from '@/lib/page-state'
import { sourceNames } from '@/lib/types'
import { Button, cx, Empty, ErrorNote, IconButton, Input, PageHeader, Panel, Select, Spinner, Tabs } from '@/ui/kit'
import { Modal } from '@/ui/overlay'
import { notify } from '@/ui/toast'

type Kind = 'missing' | 'cutoff'
type Row = {
  item_id: number
  media_type: string
  title: string
  year: number
  last_search_at: number | null
  episode_id?: number | null
  season_number?: number | null
  episode_number?: number | null
  episode_title?: string | null
  date: string | null
  resolution?: number
  source?: string
}
/** A title, with how many of its episodes are on the list. With only one, it says which. */
type Title = Row & { count: number }
type Wanted<T> = { kind: Kind; rows: T[]; total: number; titles: number; missing: number; cutoff: number }
type Outcome = { grabbed?: string[]; warnings?: string[]; note?: string; started?: boolean }
/** Something ticked: a title, or one episode of it. */
type Pick = { item: number; episode?: number }

const pickKey = (p: Pick) => (p.episode ? `e${p.episode}` : `i${p.item}`)
const PAGE = 100
const EPISODES = 50

const tick = 'size-4 accent-(--accent)'
const episodeCode = (r: Row) => `${r.season_number}x${pad2(r.episode_number ?? 0)}`
const plural = (n: number, one: string, many: string) => `${n} ${n === 1 ? one : many}`

function useAfterChange() {
  const qc = useQueryClient()
  return () => {
    for (const key of ['wanted', 'library', 'item', 'calendar']) void qc.invalidateQueries({ queryKey: [key] })
  }
}

function useStop(kind: Kind, onDone?: () => void) {
  const changed = useAfterChange()
  return useMutation({
    mutationFn: (v: { picks: Pick[]; name?: string }) =>
      api.post<{ films: number; episodes: number }>('/wanted/unmonitor', { kind, item_ids: v.picks.filter((p) => !p.episode).map((p) => p.item), episode_ids: v.picks.flatMap((p) => p.episode ?? []) }),
    onSuccess: (d, v) => {
      const parts = [d.films > 0 && plural(d.films, 'film', 'films'), d.episodes > 0 && plural(d.episodes, 'episode', 'episodes')].filter(Boolean)
      notify.success(`Stopped monitoring ${v.name ?? parts.join(' and ')}`, "You can start again from the title's own page.")
      changed()
      onDone?.()
    },
    onError: (e) => notify.error('Could not change that', errorMessage(e)),
  })
}

/** Search and stop buttons for a title or one episode. */
function RowActions({ row, kind, count = 1, onStopMany }: { row: Row; kind: Kind; count?: number; onStopMany?: () => void }) {
  const qc = useQueryClient()
  const stop = useStop(kind)
  const name = row.episode_id ? `${row.title} ${episodeCode(row)}` : row.title
  const search = useMutation({
    mutationFn: () => api.post<Outcome>(row.episode_id ? `/library/${row.item_id}/episodes/${row.episode_id}/search` : `/library/${row.item_id}/search`, { upgrades: kind === 'cutoff' }),
    onSuccess: (o) => {
      if (o.started) notify.info(`Searching for ${name}`, 'This can take a few minutes for a whole series. Grabs appear in Activity.')
      else if (o.grabbed?.length) notify.success('Release grabbed', o.grabbed[0])
      else notify.info(`Nothing grabbed for ${name}`, o.note || 'No acceptable release was found.')
      o.warnings?.slice(0, 2).forEach((w) => notify.error('Indexer problem', w))
      void qc.invalidateQueries({ queryKey: ['wanted'] })
    },
    onError: (e) => notify.error('Search failed', errorMessage(e)),
  })
  return (
    <div className="flex justify-end">
      <IconButton label={`Search for ${name}`} disabled={search.isPending} onClick={() => search.mutate()}>
        {search.isPending ? <Spinner /> : <Search />}
      </IconButton>
      <IconButton label={`Stop monitoring ${name}`} disabled={stop.isPending} onClick={() => (count > 1 && onStopMany ? onStopMany() : stop.mutate({ picks: [{ item: row.item_id, episode: row.episode_id ?? undefined }], name }))}>
        <BookmarkX />
      </IconButton>
    </div>
  )
}

const quality = (r: Row) => `${r.resolution ? `${r.resolution}p` : ''} ${sourceNames[r.source ?? ''] ?? r.source ?? ''}`.trim() || 'Unknown quality'

/** `many` is a title standing for several episodes, whose files differ. */
function Facts({ row, kind, many }: { row: Row; kind: Kind; many?: boolean }) {
  const fact = kind === 'cutoff' ? (many ? '' : quality(row)) : fmtIsoDate(row.date) || 'Unknown'
  return (
    <>
      <td className="hidden px-2 py-2 whitespace-nowrap text-muted md:table-cell">{fact}</td>
      <td className="hidden px-2 py-2 text-right whitespace-nowrap text-muted sm:table-cell">{fmtAgo(row.last_search_at)}</td>
    </>
  )
}

/** The same facts under the title, on a screen too narrow for their columns. */
function SmallFacts({ row, kind }: { row: Row; kind: Kind }) {
  return <span className="block text-xs text-muted md:hidden">{kind === 'cutoff' ? quality(row) : `Out since ${fmtIsoDate(row.date) || 'an unknown date'}`}</span>
}

function EpisodeRows({ title, kind, picked, toggle }: { title: Title; kind: Kind; picked: Map<string, Pick>; toggle: (p: Pick) => void }) {
  const q = useInfiniteQuery({
    queryKey: ['wanted', 'episodes', kind, title.item_id],
    queryFn: ({ pageParam }) => api.get<Wanted<Row>>(`/wanted?kind=${kind}&item=${title.item_id}&sort=title&limit=${EPISODES}&offset=${pageParam}`),
    initialPageParam: 0,
    getNextPageParam: (last, _all, offset) => (offset + EPISODES < last.total ? offset + EPISODES : undefined),
  })
  const whole = picked.has(pickKey({ item: title.item_id }))
  if (!q.data) {
    return (
      <tr>
        <td colSpan={5} className="px-4 py-3">
          {q.error ? <ErrorNote>{errorMessage(q.error)}</ErrorNote> : <Spinner />}
        </td>
      </tr>
    )
  }
  const total = q.data.pages[q.data.pages.length - 1].total
  const rows = q.data.pages.flatMap((p) => p.rows)
  return (
    <>
      {rows.map((r) => {
        const pick = { item: r.item_id, episode: r.episode_id ?? undefined }
        return (
          <tr key={r.episode_id} className="bg-ink/3">
            <td className="py-2 pr-2 pl-4">
              <input type="checkbox" aria-label={`Select ${r.title} ${episodeCode(r)}`} disabled={whole} checked={whole || picked.has(pickKey(pick))} onChange={() => toggle(pick)} className={tick} />
            </td>
            <td className="py-2 pr-2 pl-6">
              <span className="tabular-nums">{episodeCode(r)}</span>
              {r.episode_title && <span className="text-muted"> · {r.episode_title}</span>}
              <SmallFacts row={r} kind={kind} />
            </td>
            <Facts row={r} kind={kind} />
            <td className="py-1 pr-2">
              <RowActions row={r} kind={kind} />
            </td>
          </tr>
        )
      })}
      {q.hasNextPage && (
        <tr className="bg-ink/3">
          <td colSpan={5} className="px-4 py-2 text-center">
            <Button size="sm" variant="quiet" loading={q.isFetchingNextPage} onClick={() => void q.fetchNextPage()}>
              Show more of {total} episodes
            </Button>
          </td>
        </tr>
      )}
    </>
  )
}

export function WantedPage() {
  const [params, choose] = useUrlChoices()
  const kind: Kind = params.get('kind') === 'cutoff' ? 'cutoff' : 'missing'
  const asked = params.get('type')
  const type = asked === 'movie' || asked === 'tv' ? asked : 'all'
  const natural = kind === 'missing' ? 'out' : 'title'
  const wish = params.get('sort') ?? ''
  const sort = ['out', 'title', 'searched'].includes(wish) ? wish : natural
  const term = params.get('q') ?? ''
  const [text, setText] = useUrlText(term, (q) => choose({ q }))

  const [picked, setPicked] = useState<Map<string, Pick>>(new Map())
  const [open, setOpen] = useState<Set<number>>(new Set())
  // What is about to stop being monitored, while that is being confirmed.
  const [stopping, setStopping] = useState<{ picks: Pick[]; title: string } | null>(null)
  useEffect(() => setPicked(new Map()), [kind, type, term])

  const q = useInfiniteQuery({
    queryKey: ['wanted', 'titles', kind, type, term, sort],
    queryFn: ({ pageParam }) => {
      const p = new URLSearchParams({ kind, sort, limit: String(PAGE), offset: String(pageParam) })
      if (type !== 'all') p.set('type', type)
      if (term) p.set('q', term)
      return api.get<Wanted<Title>>(`/wanted/titles?${p}`)
    },
    initialPageParam: 0,
    getNextPageParam: (last, _all, offset) => (offset + PAGE < last.titles ? offset + PAGE : undefined),
    // Typing in the filter keeps the list in place. The other tab is another list.
    placeholderData: (prev, query) => (query?.queryKey[2] === kind ? prev : undefined),
  })
  const latest = q.data?.pages[q.data.pages.length - 1]
  const rows = q.data?.pages.flatMap((p) => p.rows) ?? []
  const filtered = term !== '' || type !== 'all'
  const longest = kind === 'missing' ? latest?.missing : latest?.cutoff

  const search = useMutation({
    mutationFn: (what: Pick[] | 'all') =>
      api.post<{ started: number }>(
        '/wanted/search',
        what === 'all'
          ? { all: true, filter: { kind, type: type === 'all' ? '' : type, q: term } }
          : { item_ids: what.filter((p) => !p.episode).map((p) => p.item), episode_ids: what.flatMap((p) => p.episode ?? []), upgrades: kind === 'cutoff' },
      ),
    onSuccess: (d, what) => {
      const left = what === 'all' ? (latest?.titles ?? 0) - d.started : 0
      notify.info(`Searching for ${d.started} ${what !== 'all' && what.some((p) => p.episode) ? 'selected' : d.started === 1 ? 'title' : 'titles'}`, `This runs in the background. Grabs show up in Activity.${left > 0 ? ' Titles searched longest ago go first; press it again later for the rest.' : ''}`)
      setPicked(new Map())
    },
    onError: (e) => notify.error(errorMessage(e)),
  })
  const stop = useStop(kind, () => {
    setStopping(null)
    setPicked(new Map())
  })
  // A ticked title speaks for its episodes, so they are not sent as well.
  const picks = [...picked.values()].filter((p) => !p.episode || !picked.has(pickKey({ item: p.item })))
  const toggle = (p: Pick) => {
    const next = new Map(picked)
    if (!next.delete(pickKey(p))) next.set(pickKey(p), p)
    setPicked(next)
  }
  const allPicked = rows.length > 0 && rows.every((r) => picked.has(pickKey({ item: r.item_id })))
  const fold = (id: number) => {
    const next = new Set(open)
    if (!next.delete(id)) next.add(id)
    setOpen(next)
  }

  return (
    <div>
      <PageHeader
        title="Wanted"
        subtitle={kind === 'missing' ? 'Monitored films and aired episodes that are not in the library yet.' : 'Files that are below the quality their preset is aiming for.'}
        actions={
          rows.length > 0 && (
            <>
              {picks.length > 0 && (
                <>
                  <Button variant="quiet" icon={<BookmarkX />} onClick={() => setStopping({ picks, title: `Stop monitoring ${picks.length} selected?` })}>
                    Stop monitoring
                  </Button>
                  <Button icon={<Search />} loading={search.isPending} onClick={() => search.mutate(picks)}>
                    Search {picks.length} selected
                  </Button>
                </>
              )}
              <Button variant="primary" icon={<Search />} loading={search.isPending} onClick={() => search.mutate('all')}>
                {filtered && latest ? `Search all ${latest.titles} shown` : 'Search all'}
              </Button>
            </>
          )
        }
      />
      <div className="mb-5 flex flex-wrap items-center gap-3">
        <Tabs
          label="List"
          value={kind}
          onChange={(v) => choose({ kind: v === 'cutoff' ? v : '', sort: '' })}
          options={[
            { value: 'missing', label: `Missing${latest ? ` (${latest.missing})` : ''}` },
            { value: 'cutoff', label: `Could be better${latest ? ` (${latest.cutoff})` : ''}` },
          ]}
        />
        {(filtered || !!longest) && (
          <div className="flex min-w-0 flex-wrap items-center gap-2 md:ml-auto">
            <Tabs
              label="Show"
              value={type}
              onChange={(v) => choose({ type: v === 'all' ? '' : v })}
              options={[
                { value: 'all', label: 'Both' },
                { value: 'movie', label: 'Films' },
                { value: 'tv', label: 'Series' },
              ]}
            />
            <div className="relative">
              <Search className="pointer-events-none absolute top-1/2 left-3 size-4 -translate-y-1/2 text-muted" />
              <Input aria-label="Filter by title" placeholder="Filter" value={text} onChange={(e) => setText(e.target.value)} className="h-9 w-40! pl-9" />
            </div>
            <Select aria-label="Sort by" value={sort} onChange={(e) => choose({ sort: e.target.value === natural ? '' : e.target.value })} className="h-9 w-48!">
              <option value="out">Newest first</option>
              <option value="title">Title</option>
              <option value="searched">Searched longest ago</option>
            </Select>
          </div>
        )}
      </div>
      {q.isLoading ? (
        <div className="flex justify-center p-16">
          <Spinner className="size-7" />
        </div>
      ) : q.error ? (
        <ErrorNote>{errorMessage(q.error)}</ErrorNote>
      ) : rows.length === 0 ? (
        filtered && longest ? (
          <Empty title="Nothing matches">Try a different filter.</Empty>
        ) : (
          <Empty icon={<PartyPopper />} title={kind === 'missing' ? 'Nothing is missing' : 'Nothing to improve'}>
            {kind === 'missing' ? 'Every monitored title that is out is in the library.' : 'Every file meets its preset, or upgrades are switched off.'}
          </Empty>
        )
      ) : (
        <>
          <Panel className="overflow-hidden">
            <table className="w-full text-left text-sm">
              <thead className="border-b border-line text-[12px] text-muted">
                <tr>
                  <th className="w-10 py-2.5 pr-2 pl-4">
                    <input type="checkbox" aria-label="Select all" checked={allPicked} onChange={() => setPicked(allPicked ? new Map() : new Map(rows.map((r) => [pickKey({ item: r.item_id }), { item: r.item_id }])))} className={tick} />
                  </th>
                  <th className="px-2 py-2.5 font-semibold">Title</th>
                  <th className="hidden px-2 py-2.5 font-semibold md:table-cell">{kind === 'missing' ? 'Out since' : 'Has now'}</th>
                  <th className="hidden px-2 py-2.5 text-right font-semibold sm:table-cell">Last searched</th>
                  <th className="w-22">
                    <span className="sr-only">Actions</span>
                  </th>
                </tr>
              </thead>
              <tbody className="divide-y divide-line">
                {rows.map((r) => {
                  const pick = { item: r.item_id }
                  const many = r.count > 1
                  const shown = many && open.has(r.item_id)
                  return (
                    <Fragment key={r.item_id}>
                      <tr>
                        <td className="py-2 pr-2 pl-4">
                          <input type="checkbox" aria-label={`Select ${r.title}`} checked={picked.has(pickKey(pick))} onChange={() => toggle(pick)} className={tick} />
                        </td>
                        <td className="px-2 py-2">
                          <Link to={`/library/${r.item_id}`} className="font-medium hover:text-accent">
                            {r.title}
                          </Link>
                          {many ? (
                            <button
                              type="button"
                              aria-expanded={shown}
                              aria-label={`${shown ? 'Hide' : 'Show'} ${r.count} episodes of ${r.title}`}
                              onClick={() => fold(r.item_id)}
                              className="ml-2 inline-flex h-6 items-center gap-1 rounded-full bg-ink/8 pr-1.5 pl-2.5 text-xs font-medium whitespace-nowrap text-muted hover:text-ink"
                            >
                              {r.count} episodes
                              <ChevronDown className={cx('size-3.5 transition-transform', shown && 'rotate-180')} aria-hidden />
                            </button>
                          ) : r.episode_id ? (
                            <span className="text-muted">
                              {' '}
                              {episodeCode(r)}
                              {r.episode_title ? ` · ${r.episode_title}` : ''}
                            </span>
                          ) : (
                            r.year > 0 && <span className="text-muted"> {r.year}</span>
                          )}
                          {!many && <SmallFacts row={r} kind={kind} />}
                        </td>
                        <Facts row={r} kind={kind} many={many} />
                        <td className="py-1 pr-2">
                          <RowActions row={r} kind={kind} count={r.count} onStopMany={() => setStopping({ picks: [pick], title: `Stop monitoring ${r.count} episodes of ${r.title}?` })} />
                        </td>
                      </tr>
                      {shown && <EpisodeRows title={r} kind={kind} picked={picked} toggle={toggle} />}
                    </Fragment>
                  )
                })}
              </tbody>
            </table>
          </Panel>
          {q.hasNextPage && latest && (
            <div className="mt-4 flex flex-col items-center gap-2">
              <Button loading={q.isFetchingNextPage} onClick={() => void q.fetchNextPage()}>
                Load more
              </Button>
              <p className="text-[13px] text-muted">
                Showing {rows.length} of {latest.titles} titles
              </p>
            </div>
          )}
        </>
      )}
      <Modal
        open={stopping !== null}
        onClose={() => setStopping(null)}
        title={stopping?.title ?? ''}
        footer={
          <>
            <Button variant="quiet" onClick={() => setStopping(null)}>
              Cancel
            </Button>
            <Button variant="primary" loading={stop.isPending} onClick={() => stopping && stop.mutate({ picks: stopping.picks })}>
              Stop monitoring
            </Button>
          </>
        }
      >
        <p className="text-sm text-muted">Marrow stops looking for them and they leave this list. For a series, only the episodes listed here are affected: new ones are still fetched. Nothing is deleted.</p>
      </Modal>
    </div>
  )
}
