import { useQuery } from '@tanstack/react-query'
import { Bookmark, BookmarkX, Clapperboard, ListChecks, Plus, Tv } from 'lucide-react'
import { memo, useCallback, useDeferredValue, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { useLocation, useNavigationType, useSearchParams } from 'react-router'

import { api, errorMessage } from '@/lib/api'
import { fmtBytes } from '@/lib/format'
import { useMe } from '@/lib/session'
import type { LibraryRow, MediaType } from '@/lib/types'
import { Button, Empty, ErrorNote, PageHeader, Spinner } from '@/ui/kit'
import { PosterCard, PosterGrid, PosterStatus } from '@/ui/media'

import { LibraryFilters } from './LibraryFilters'
import { LibraryTable, useMonitorToggle, usePresetName } from './LibraryTable'
import { More } from './More'
import { filterRows, noFilters, readPrefs, readView, savePrefs, sortRows, sorts, writeView, type Dir, type Filters, type Layout, type SortKey, type View } from './libraryView'

const addressNow = () => new URLSearchParams(window.location.search)

/**
 * The view, kept in step with the address. The page changes at once and the
 * address follows, so a control never waits for the router. Changes replace
 * the current history entry: Back leaves the page instead of undoing filters
 * one by one.
 */
function useView(type: MediaType) {
  const [params, setParams] = useSearchParams()
  const [prefs, setPrefs] = useState(() => readPrefs(type))
  const [view, setView] = useState<View>(() => readView(params, type, prefs))
  const latest = useRef(view)
  const written = useRef(params.toString())
  const timer = useRef<ReturnType<typeof setTimeout>>(undefined)

  const show = (next: View) => {
    latest.current = next
    setView(next)
  }
  const write = () => {
    clearTimeout(timer.current)
    timer.current = undefined
    const next = writeView(latest.current)
    written.current = next.toString()
    setParams(next, { replace: true })
  }
  const change = (part: Partial<View>) => {
    show({ ...latest.current, ...part })
    write()
  }
  // Typing writes the address when it pauses, not on every key.
  const typing = (q: string) => {
    show({ ...latest.current, q })
    clearTimeout(timer.current)
    timer.current = setTimeout(write, 300)
  }
  const typed = () => {
    if (timer.current !== undefined) write()
  }
  useEffect(() => () => clearTimeout(timer.current), [])

  // The address changed some other way, such as the side menu's link to this page.
  useEffect(() => {
    const now = addressNow()
    if (now.toString() === written.current) return
    clearTimeout(timer.current)
    timer.current = undefined
    written.current = now.toString()
    show(readView(now, type, prefs))
  }, [params, type, prefs])

  const remember = (part: Partial<typeof prefs>) => {
    const next = { ...prefs, ...part }
    setPrefs(next)
    savePrefs(type, next)
  }
  return {
    view,
    layout: prefs.layout,
    setLayout: (layout: Layout) => remember({ layout }),
    typing,
    typed,
    filter: (part: Partial<Filters>) => change(part),
    clear: () => change(noFilters),
    sort: (sort: SortKey, dir: Dir) => {
      remember({ sort, dir })
      change({ sort, dir })
    },
  }
}

const STEP = 200
const places = new Map<string, { top: number; limit: number }>()

/**
 * Draws a long list in steps, and brings Back from a title to the same place
 * in it, not only to the same list.
 */
function useSteps(ready: boolean, view: View) {
  const { key } = useLocation()
  const back = useNavigationType() === 'POP'
  const [from] = useState(() => (back ? places.get(key) : undefined))
  const [limit, setLimit] = useState(from?.limit ?? STEP)
  const [drawn, setDrawn] = useState(view)
  if (drawn !== view) {
    // Another view starts from its top.
    setDrawn(view)
    setLimit(STEP)
  }
  const here = useRef({ key, limit })
  const done = useRef(false)
  useLayoutEffect(() => {
    here.current = { key, limit }
  }, [key, limit])
  useLayoutEffect(() => {
    if (!ready || done.current) return
    done.current = true
    if (from) document.getElementById('main')?.scrollTo(0, from.top)
  }, [ready, from])
  useLayoutEffect(() => () => void places.set(here.current.key, { top: document.getElementById('main')?.scrollTop ?? 0, limit: here.current.limit }), [])
  const more = useCallback(() => setLimit((n) => n + STEP), [])
  return { limit, more }
}

/** Kept apart, with the tables, so typing in the filter box does not redraw a big library on every key. */
const Posters = memo(function Posters({ type, rows, limit, onMore }: { type: MediaType; rows: LibraryRow[]; limit: number; onMore: () => void }) {
  const { can } = useMe()
  const toggleMonitor = useMonitorToggle(type)
  return (
    <>
      <PosterGrid>
        {rows.slice(0, limit).map((r) => (
          <div key={r.id} className="group/title relative">
            <PosterCard
              to={`/library/${r.id}`}
              src={r.poster_url}
              title={r.title}
              type={r.media_type}
              subtitle={type === 'tv' ? `${r.year || ''}${r.episode_count ? ` · ${r.episode_have}/${r.episode_count} episodes` : ''}` : r.year || ''}
              badge={<PosterStatus status={r.status} monitored={r.monitored} ended={r.series_status === 'ended'} />}
            />
            {can('editor') && (
              // Beside the link, not inside it. Touch screens have no hover to show it with, so there it is in the table only.
              <div className="pointer-events-none absolute inset-x-0 top-0 flex aspect-2/3 items-end justify-end p-2 [@media(hover:none)]:hidden">
                <button
                  type="button"
                  aria-label={`Monitor ${r.title}`}
                  title={r.monitored ? 'Stop monitoring' : 'Monitor'}
                  aria-pressed={r.monitored}
                  onClick={() => toggleMonitor(r)}
                  className="pointer-events-auto flex size-8 items-center justify-center rounded-full bg-black/70 text-white opacity-0 backdrop-blur-sm transition-opacity group-hover/title:opacity-100 hover:bg-black/85 focus-visible:opacity-100 [&_svg]:size-4"
                >
                  {r.monitored ? <Bookmark className="fill-current" /> : <BookmarkX />}
                </button>
              </div>
            )}
          </div>
        ))}
      </PosterGrid>
      <More shown={limit} of={rows.length} onMore={onMore} />
    </>
  )
})

export function Library({ type }: { type: MediaType }) {
  const { can } = useMe()
  const v = useView(type)
  const [picked, setPicked] = useState<Set<number>>(new Set())
  const setLayout = (l: Layout) => {
    v.setLayout(l)
    setPicked(new Set())
  }
  const q = useQuery({ queryKey: ['library', type], queryFn: () => api.get<LibraryRow[]>(`/library?type=${type}`) })
  const noun = type === 'tv' ? 'series' : 'films'
  const library = useMemo(() => q.data ?? [], [q.data])
  // The box answers every key; a big list may follow a moment later.
  const view = useDeferredValue(v.view)
  const steps = useSteps(!!q.data, view)
  const presetName = usePresetName()
  const rows = useMemo(() => sortRows(filterRows(library, view), view.sort, view.dir, presetName), [library, view, presetName])
  const total = library.length
  const size = useMemo(() => library.reduce((n, r) => n + r.size_bytes, 0), [library])
  // A click on a column sorts by it; a second click turns the order round.
  const head = useRef((_: SortKey) => {})
  useEffect(() => {
    head.current = (k) => v.sort(k, k !== v.view.sort ? sorts[k].first : v.view.dir === 'asc' ? 'desc' : 'asc')
  })
  const sortBy = useCallback((k: SortKey) => head.current(k), [])

  return (
    <div>
      <PageHeader
        title={type === 'tv' ? 'Series' : 'Films'}
        subtitle={total > 0 ? `${total} ${type === 'tv' ? 'series' : total === 1 ? 'film' : 'films'}${size > 0 ? ` · ${fmtBytes(size)}` : ''}` : undefined}
        actions={
          <>
            {/* The table is where titles are ticked and changed together. */}
            {can('editor') && total > 0 && v.layout === 'posters' && (
              <Button icon={<ListChecks />} title="Tick titles in the table and change them together" onClick={() => setLayout('table')}>
                Edit many
              </Button>
            )}
            {can('requester') && (
              <Button variant="primary" icon={<Plus />} to={`/discover?type=${type}`}>
                {can('editor') ? 'Add' : 'Request'}
              </Button>
            )}
          </>
        }
      />
      {total > 0 && (
        <LibraryFilters
          type={type}
          noun={noun}
          rows={library}
          shown={rows.length}
          view={v.view}
          counted={view}
          onText={v.typing}
          onTextDone={v.typed}
          onFilter={v.filter}
          onSort={v.sort}
          onClear={v.clear}
          layout={v.layout}
          onLayout={setLayout}
        />
      )}
      {q.isLoading ? (
        <div className="flex justify-center p-16">
          <Spinner className="size-7" />
        </div>
      ) : q.error && !q.data ? (
        <ErrorNote>{errorMessage(q.error)}</ErrorNote>
      ) : total === 0 ? (
        <Empty
          icon={type === 'tv' ? <Tv /> : <Clapperboard />}
          title={`No ${noun} yet`}
          action={
            can('requester') && (
              <Button variant="primary" to={`/discover?type=${type}`}>
                Find something to {can('editor') ? 'add' : 'request'}
              </Button>
            )
          }
        >
          Search for a title and Marrow will find it, download it and keep it organised.
        </Empty>
      ) : rows.length === 0 ? (
        <Empty title="Nothing matches" action={<Button onClick={v.clear}>Clear filters</Button>}>
          No {noun} fit all the filters that are on.
        </Empty>
      ) : v.layout === 'table' ? (
        <LibraryTable type={type} library={library} rows={rows} sort={view.sort} dir={view.dir} onSort={sortBy} limit={steps.limit} onMore={steps.more} picked={picked} setPicked={setPicked} />
      ) : (
        <Posters type={type} rows={rows} limit={steps.limit} onMore={steps.more} />
      )}
    </div>
  )
}
