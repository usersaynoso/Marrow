import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Clapperboard, Tv } from 'lucide-react'
import { useEffect, useState, type ReactNode } from 'react'
import { Link } from 'react-router'

import { api, errorMessage } from '@/lib/api'
import { useMe } from '@/lib/session'
import { shownStatus, type ShownStatus } from '@/lib/status'
import { monitorModeNames, orderingNames, type Discovered, type ItemStatus, type LibraryOptions, type MediaType } from '@/lib/types'

import { Badge, Button, ErrorNote, Field, Note, Select, Toggle, cx } from './kit'
import { Advanced, Drawer } from './overlay'
import { notify } from './toast'

const statusTone = { unmonitored: 'neutral', available: 'good', partial: 'accent', downloading: 'accent', wanted: 'warn', unreleased: 'neutral' } as const
const statusLabel: Record<ShownStatus, string> = { unmonitored: 'Unmonitored', available: 'Available', partial: 'Partial', downloading: 'Downloading', wanted: 'Wanted', unreleased: 'Not released' }

/** A series that has finished and has nothing to fetch is "Ended", not "Not released": no more will come. */
const label = (s: ShownStatus, ended?: boolean) => (ended && s === 'unreleased' ? 'Ended' : statusLabel[s])

/** Pass `monitored` whenever it is known: an unmonitored title is never "Wanted" (see shownStatus). */
export function StatusBadge({ status, monitored = true, ended }: { status: ItemStatus | string; monitored?: boolean; ended?: boolean }) {
  const s = shownStatus({ status: status as ItemStatus, monitored })
  return <Badge tone={statusTone[s] ?? 'neutral'}>{label(s, ended) ?? status}</Badge>
}

const statusDot = { unmonitored: 'bg-white/50', available: 'bg-good', partial: 'bg-accent', downloading: 'bg-accent', wanted: 'bg-warn', unreleased: 'bg-white/50' } as const

function PosterPill({ dot, children }: { dot: string; children: ReactNode }) {
  return (
    <span className="inline-flex h-5.5 items-center gap-1.5 rounded-full bg-black/70 px-2 text-[11.5px] font-semibold whitespace-nowrap text-white backdrop-blur-sm">
      <span className={cx('size-2 rounded-full', dot)} aria-hidden />
      {children}
    </span>
  )
}

/** A title's state, readable on top of any poster: its status, and whether Marrow is still looking after it. */
export function PosterStatus({ status, monitored, ended }: { status: ItemStatus | string; monitored: boolean; ended?: boolean }) {
  const s = shownStatus({ status: status as ItemStatus, monitored })
  return (
    <span className="flex flex-col items-start gap-1">
      {(monitored || s === 'available' || s === 'partial' || s === 'downloading' || (ended && s === 'unreleased')) && <PosterPill dot={statusDot[s] ?? 'bg-white/50'}>{label(s, ended) ?? status}</PosterPill>}
      {!monitored && <PosterPill dot="bg-white/50">Unmonitored</PosterPill>}
    </span>
  )
}

export function Poster({ src, title, type, className }: { src: string; title: string; type?: MediaType; className?: string }) {
  const [broken, setBroken] = useState(false)
  const Icon = type === 'tv' ? Tv : Clapperboard
  return (
    <div className={cx('relative aspect-2/3 overflow-hidden rounded-2xl bg-raised', className)}>
      {src && !broken ? (
        <img src={src} alt="" loading="lazy" decoding="async" onError={() => setBroken(true)} className="size-full object-cover" />
      ) : (
        <div className="flex size-full flex-col items-center justify-center gap-2 p-3 text-center text-muted">
          <Icon className="size-7" />
          <span className="line-clamp-3 text-xs font-medium">{title}</span>
        </div>
      )}
    </div>
  )
}

/** A poster with a caption; the whole card is one link or button. */
export function PosterCard({ to, onClick, src, title, subtitle, type, badge, corner }: { to?: string; onClick?: () => void; src: string; title: string; subtitle?: ReactNode; type?: MediaType; badge?: ReactNode; corner?: ReactNode }) {
  const body = (
    <>
      <div className="relative">
        <Poster src={src} title={title} type={type} className="transition-transform duration-200 group-hover:scale-[1.02] group-focus-visible:scale-[1.02]" />
        {badge && <div className="absolute top-2 left-2">{badge}</div>}
        {corner && <div className="absolute top-2 right-2">{corner}</div>}
      </div>
      <p className="mt-2 truncate text-[13px] font-semibold">{title}</p>
      {subtitle && <p className="truncate text-xs text-muted">{subtitle}</p>}
    </>
  )
  const cls = 'group block w-full cursor-pointer rounded-2xl text-left focus-visible:outline-2 focus-visible:outline-offset-4 focus-visible:outline-accent'
  return to ? (
    <Link to={to} className={cls}>
      {body}
    </Link>
  ) : (
    <button type="button" onClick={onClick} className={cls}>
      {body}
    </button>
  )
}

export function PosterGrid({ children }: { children: ReactNode }) {
  return <div className="grid grid-cols-[repeat(auto-fill,minmax(8.5rem,1fr))] gap-x-4 gap-y-6 sm:grid-cols-[repeat(auto-fill,minmax(10rem,1fr))]">{children}</div>
}

export function useLibraryOptions() {
  return useQuery({ queryKey: ['library-options'], queryFn: () => api.get<LibraryOptions>('/library/options'), staleTime: 30_000 })
}

/**
 * Add-to-library or request drawer for a discovered title. Editors add
 * directly; requesters send a request.
 */
export function AddDrawer({ target, onClose }: { target: Discovered | null; onClose: () => void }) {
  const { can } = useMe()
  const qc = useQueryClient()
  const opts = useLibraryOptions()
  const canAdd = can('editor')
  const type = target?.media_type ?? 'movie'
  const detail = useQuery({
    queryKey: ['metadata', type, target?.tmdb_id],
    queryFn: () => api.get<{ item: { seasons?: { number: number; title: string; episodes: unknown[] }[] } }>(`/metadata/${type}/${target!.tmdb_id}`),
    enabled: !!target && type === 'tv',
  })
  const [preset, setPreset] = useState('')
  const [root, setRoot] = useState('')
  const [mode, setMode] = useState('all')
  const [ordering, setOrdering] = useState('aired')
  const [packs, setPacks] = useState(false)
  const [specials, setSpecials] = useState(false)
  const [search, setSearch] = useState(true)
  const [seasons, setSeasons] = useState<number[]>([])
  const [error, setError] = useState<string | null>(null)

  const roots = opts.data?.roots.filter((r) => r.media_type === type) ?? []
  useEffect(() => {
    if (!target || !opts.data) return
    const d = opts.data.defaults[type]
    setPreset(String(d?.preset_id ?? opts.data.presets[0]?.id ?? ''))
    const match = roots.find((r) => r.storage_backend_id === d?.storage_backend_id && r.path === d?.root_path) ?? roots[0]
    setRoot(match ? String(match.id) : '')
    setMode('all')
    setOrdering('aired')
    setPacks(false)
    setSpecials(false)
    setSearch(true)
    setSeasons([])
    setError(null)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [target?.tmdb_id, target?.media_type, opts.data])

  const done = () => {
    for (const key of ['library', 'discover', 'requests', 'quota', 'home', 'search']) void qc.invalidateQueries({ queryKey: [key] })
    onClose()
  }
  const add = useMutation({
    mutationFn: () => {
      const r = roots.find((x) => String(x.id) === root)
      return api.post('/library', {
        media_type: type,
        tmdb_id: target!.tmdb_id,
        preset_id: preset ? Number(preset) : null,
        storage_backend_id: r?.storage_backend_id ?? null,
        root_path: r?.path ?? '',
        monitor_mode: mode,
        ordering_type: ordering,
        season_packs_first: packs,
        specials_enabled: specials,
        search_on_add: search,
      })
    },
    onSuccess: () => {
      notify.success(`${target!.title} added`)
      done()
    },
    onError: (e) => setError(errorMessage(e)),
  })
  const request = useMutation({
    mutationFn: () => api.post<{ status: string }>('/requests', { media_type: type, tmdb_id: target!.tmdb_id, seasons }),
    onSuccess: (r) => {
      notify.success(r.status === 'approved' ? `${target!.title} approved and added` : `Request sent for ${target!.title}`)
      done()
    },
    onError: (e) => setError(errorMessage(e)),
  })
  const realSeasons = detail.data?.item.seasons?.filter((s) => s.number > 0) ?? []

  return (
    <Drawer
      open={!!target}
      onClose={onClose}
      title={target ? `${target.title}${target.year ? ` (${target.year})` : ''}` : ''}
      description={type === 'tv' ? 'Series' : 'Film'}
      footer={
        <>
          <Button variant="quiet" onClick={onClose}>
            Cancel
          </Button>
          {canAdd ? (
            <Button variant="primary" loading={add.isPending} onClick={() => add.mutate()}>
              Add to library
            </Button>
          ) : (
            <Button variant="primary" loading={request.isPending} onClick={() => request.mutate()}>
              Send request
            </Button>
          )}
        </>
      }
    >
      {target && (
        <div className="flex flex-col gap-4">
          <div className="flex gap-4">
            <Poster src={target.poster_url} title={target.title} type={type} className="w-24 shrink-0" />
            <p className="line-clamp-8 text-[13px] text-muted">{target.overview || 'No description available.'}</p>
          </div>
          {canAdd ? (
            <>
              <Field label="Quality preset">
                <Select value={preset} onChange={(e) => setPreset(e.target.value)}>
                  {opts.data?.presets.map((p) => (
                    <option key={p.id} value={p.id}>
                      {p.name}
                    </option>
                  ))}
                </Select>
              </Field>
              {roots.length > 0 ? (
                <Field label="Save to">
                  <Select value={root} onChange={(e) => setRoot(e.target.value)}>
                    {roots.map((r) => (
                      <option key={r.id} value={r.id}>
                        {r.backend_name}: {r.path}
                      </option>
                    ))}
                  </Select>
                </Field>
              ) : (
                <Note tone="warn">No {type === 'tv' ? 'series' : 'film'} folder is set up yet. You can add this now and choose where it goes under Settings, Storage, before anything downloads.</Note>
              )}
              {type === 'tv' && (
                <Field label="Monitor">
                  <Select value={mode} onChange={(e) => setMode(e.target.value)}>
                    {opts.data?.monitor_modes.map((m) => (
                      <option key={m} value={m}>
                        {monitorModeNames[m] ?? m}
                      </option>
                    ))}
                  </Select>
                </Field>
              )}
              <Toggle checked={search} onChange={setSearch} label="Search straight away" description="Look for a release as soon as this is added." />
              {type === 'tv' && (
                <Advanced>
                  <div className="flex flex-col gap-4">
                    <Field label="Episode ordering" hint="How release names map to episodes. Most shows use aired order; some anime needs absolute numbering.">
                      <Select value={ordering} onChange={(e) => setOrdering(e.target.value)}>
                        {opts.data?.orderings.map((o) => (
                          <option key={o} value={o}>
                            {orderingNames[o] ?? o}
                          </option>
                        ))}
                      </Select>
                    </Field>
                    <Toggle checked={packs} onChange={setPacks} label="Prefer season packs" description="Try a whole-season release before single episodes." />
                    <Toggle checked={specials} onChange={setSpecials} label="Include specials" description="Monitor Season 0 as well." />
                  </div>
                </Advanced>
              )}
            </>
          ) : (
            type === 'tv' &&
            realSeasons.length > 1 && (
              <fieldset>
                <legend className="mb-2 text-[13px] font-medium">Which seasons? Leave all off for the whole series.</legend>
                <div className="flex flex-wrap gap-2">
                  {realSeasons.map((s) => {
                    const on = seasons.includes(s.number)
                    return (
                      <button
                        key={s.number}
                        type="button"
                        aria-pressed={on}
                        onClick={() => setSeasons((cur) => (on ? cur.filter((n) => n !== s.number) : [...cur, s.number].sort((a, b) => a - b)))}
                        className={cx('h-8 rounded-full border px-3.5 text-[13px] font-medium transition-colors', on ? 'border-accent bg-accent/14 text-accent' : 'border-line text-muted hover:text-ink')}
                      >
                        Season {s.number}
                      </button>
                    )
                  })}
                </div>
              </fieldset>
            )
          )}
          <ErrorNote>{error}</ErrorNote>
        </div>
      )}
    </Drawer>
  )
}
