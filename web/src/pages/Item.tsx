import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { ArrowLeft, Bookmark, BookmarkMinus, BookmarkX, ChevronDown, ChevronLeft, ChevronRight, RefreshCw, Settings2, Trash2 } from 'lucide-react'
import { useEffect, useState, type ReactNode } from 'react'
import { Link, useNavigate, useParams } from 'react-router'

import { api, errorMessage } from '@/lib/api'
import { fmtAgo, fmtBytes, fmtDateTime, fmtDuration, fmtIsoDate } from '@/lib/format'
import { useMe } from '@/lib/session'
import { useShortcuts, useShortcutsEnabled } from '@/lib/shortcuts'
import { monitorModeNames, orderingNames, sourceNames, type Episode, type ItemDetail, type MediaFile, type Season } from '@/lib/types'
import { Badge, Button, Checkbox, Empty, Field, IconButton, Panel, Section, Select, Spinner, Toggle, cx } from '@/ui/kit'
import { PageTitle } from '@/ui/title'
import { Poster, StatusBadge, useLibraryOptions } from '@/ui/media'
import { Drawer, Modal } from '@/ui/overlay'
import { notify } from '@/ui/toast'

import { DownloadBadge, Downloads, downloadsByEpisode, useDownloads, type TitleDownload } from './title/downloads'
import { airings, CopyButton, EpisodeDetail, episodeCode, Fact, FileOrigin, fileSummary, folderOf, languageOf, OutsideLinks, sizeOf } from './title/facts'

/** Extra controls other features hang off an item (search, play, subtitles). */
export type ItemSlots = {
  actions?: (d: ItemDetail) => ReactNode
  episodeActions?: (d: ItemDetail, e: Episode) => ReactNode
  seasonActions?: (d: ItemDetail, s: Season) => ReactNode
  fileActions?: (d: ItemDetail, f: ItemDetail['files'][number]) => ReactNode
  /** Beside one of the title's downloads, by its id in the queue. */
  downloadActions?: (d: ItemDetail, download: number) => ReactNode
  below?: (d: ItemDetail) => ReactNode
}
export const itemSlots: ItemSlots = {}


/**
 * What is really being monitored. The mode is only what was chosen when the series was added:
 * episodes switched on or off since (by hand, or copied from Sonarr) are what counts.
 */
export function monitoringLabel(mode: string, specials: boolean, seasons: Season[], ended: boolean) {
  const eps = seasons.filter((s) => specials || s.season_number > 0).flatMap((s) => s.episodes)
  const on = eps.filter((e) => e.monitored).length
  // These modes switch on episodes that are announced later; a series that has ended will have none.
  const newOnes = !ended && ['all', 'future', 'missing', 'latest_season'].includes(mode)
  if (eps.length > 0 && on === 0) return newOnes ? 'New episodes only' : 'Nothing'
  if ((mode === 'all' && on < eps.length) || (mode === 'none' && on > 0)) return `${on} of ${eps.length} episodes`
  return monitorModeNames[mode] ?? mode
}

/** Whether all, some or none of a season is monitored. */
function seasonMonitoring(s: Season): 'all' | 'some' | 'none' {
  const on = s.episodes.filter((e) => e.monitored).length
  if (s.episodes.length === 0) return s.monitored ? 'all' : 'none'
  return on === 0 ? 'none' : on === s.episodes.length ? 'all' : 'some'
}
const seasonButton = {
  all: { label: 'Stop monitoring this season', icon: <Bookmark className="fill-current text-accent" /> },
  some: { label: 'Some episodes are monitored. Monitor the whole season', icon: <BookmarkMinus className="text-accent" /> },
  none: { label: 'Monitor this season', icon: <BookmarkX /> },
}

function EpisodeRow({ d, e, files, download, canEdit, onMonitor }: { d: ItemDetail; e: Episode; files: MediaFile[]; download?: TitleDownload; canEdit: boolean; onMonitor: (on: boolean) => void }) {
  const [open, setOpen] = useState(false)
  const f = files[files.length - 1]
  const detailId = `episode-${e.id}`
  return (
    <li className="px-3 py-2.5">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1.5">
        {canEdit && <Checkbox checked={e.monitored} onChange={onMonitor} label={<span className="sr-only">Monitor {episodeCode(e, 'aired')}</span>} />}
        <button type="button" aria-expanded={open} aria-controls={open ? detailId : undefined} onClick={() => setOpen(!open)} className="group flex min-w-0 flex-1 basis-44 items-center gap-2 text-left">
          <ChevronDown className={cx('size-3.5 shrink-0 text-muted transition-transform group-hover:text-ink', !open && '-rotate-90')} aria-hidden />
          <span className="hidden w-14 shrink-0 font-mono text-xs text-muted sm:block">{episodeCode(e, d.item.ordering_type)}</span>
          <span className="min-w-0 flex-1">
            <span className={cx('block text-[13px] font-medium', !open && 'truncate')}>{e.title || 'To be announced'}</span>
            <span className="block truncate text-xs text-muted">
              <span className="font-mono sm:hidden">{episodeCode(e, d.item.ordering_type)} </span>
              {e.air_date ? fmtIsoDate(e.air_date) : 'No air date yet'}
              {f && ` · ${f.resolution ? `${f.resolution}p ` : ''}${sourceNames[f.source] ?? f.source} · ${fmtBytes(f.size_bytes)}`}
            </span>
          </span>
        </button>
        <div className="ml-auto flex items-center gap-1.5">
          {itemSlots.episodeActions?.(d, e)}
          {e.status === 'available' ? <Badge tone="good">On disk</Badge> : download ? <DownloadBadge d={download} /> : e.status === 'unreleased' ? <Badge>Not aired</Badge> : e.monitored ? <Badge tone="warn">Wanted</Badge> : <Badge>Skipped</Badge>}
        </div>
      </div>
      {open && <EpisodeDetail id={detailId} e={e} files={files} />}
    </li>
  )
}

function SeasonBlock({ d, s, canEdit, open, onToggle, coming }: { d: ItemDetail; s: Season; canEdit: boolean; open: boolean; onToggle: () => void; coming: Map<number, TitleDownload> }) {
  const qc = useQueryClient()
  const id = d.item.id
  const refresh = () => void qc.invalidateQueries({ queryKey: ['item', id] })
  const season = useMutation({ mutationFn: (on: boolean) => api.put(`/library/${id}/seasons/${s.season_number}`, { monitored: on }), onSuccess: refresh, onError: (e) => notify.error(errorMessage(e)) })
  const episode = useMutation({ mutationFn: ({ ep, on }: { ep: number; on: boolean }) => api.put(`/library/${id}/episodes`, { ids: [ep], monitored: on }), onSuccess: refresh, onError: (e) => notify.error(errorMessage(e)) })
  const have = s.episodes.filter((e) => e.status === 'available').length
  const aired = s.episodes.filter((e) => e.status !== 'unreleased').length
  const toCome = s.episodes.length - aired
  const filesByEp = new Map<number, MediaFile[]>()
  for (const f of d.files) if (f.episode_id) filesByEp.set(f.episode_id, [...(filesByEp.get(f.episode_id) ?? []), f])
  const size = sizeOf(s.episodes.flatMap((e) => filesByEp.get(e.id) ?? []))
  const watching = seasonMonitoring(s)
  const facts = [
    aired > 0 ? `${have} of ${aired}` : '',
    size > 0 ? fmtBytes(size) : '',
    toCome > 0 ? `${toCome} still to air` : '',
    watching === 'some' ? `${s.episodes.filter((e) => e.monitored).length} monitored` : '',
  ].filter(Boolean)
  return (
    <Panel className="mb-3 overflow-hidden">
      <div className="flex items-center gap-1.5 p-3">
        <button type="button" aria-expanded={open} onClick={onToggle} className="flex min-w-0 flex-1 items-center gap-3 text-left">
          <ChevronDown className={cx('size-4 shrink-0 text-muted transition-transform', !open && '-rotate-90')} aria-hidden />
          <span className="min-w-0 flex-1">
            <span className="block truncate text-sm font-semibold">{s.season_number === 0 ? 'Specials' : s.title || `Season ${s.season_number}`}</span>
            <span className="mt-0.5 block text-xs text-muted tabular-nums">{facts.join(' · ') || 'No episodes listed yet'}</span>
            {aired > 0 && (
              <span className="mt-1.5 block h-1 max-w-48 overflow-hidden rounded-full bg-ink/10" aria-hidden>
                <span className={cx('block h-full rounded-full', have === aired ? 'bg-good' : 'bg-accent')} style={{ width: `${(have / aired) * 100}%` }} />
              </span>
            )}
          </span>
        </button>
        {itemSlots.seasonActions?.(d, s)}
        {canEdit && (
          <IconButton label={seasonButton[watching].label} onClick={() => season.mutate(watching !== 'all')}>
            {seasonButton[watching].icon}
          </IconButton>
        )}
      </div>
      {open && (
        <ul className="divide-y divide-line border-t border-line">
          {s.episodes.map((e) => (
            <EpisodeRow key={e.id} d={d} e={e} files={filesByEp.get(e.id) ?? []} download={coming.get(e.id)} canEdit={canEdit} onMonitor={(on) => episode.mutate({ ep: e.id, on })} />
          ))}
        </ul>
      )}
    </Panel>
  )
}

function Seasons({ d, canEdit, downloads }: { d: ItemDetail; canEdit: boolean; downloads: TitleDownload[] | undefined }) {
  // The latest season is open to begin with, unless there are a great many.
  const latest = [...d.seasons].reverse().find((s) => s.season_number > 0)
  const [open, setOpen] = useState<Set<number>>(() => new Set(latest && d.seasons.length <= 12 ? [latest.season_number] : []))
  const every = d.seasons.every((s) => open.has(s.season_number))
  const toggle = (n: number) =>
    setOpen((cur) => {
      const next = new Set(cur)
      if (!next.delete(n)) next.add(n)
      return next
    })
  const coming = downloadsByEpisode(downloads, d)
  return (
    <Section
      title="Episodes"
      actions={
        d.seasons.length > 1 && (
          <Button variant="quiet" size="sm" className="-my-1.5 -mr-3.5" onClick={() => setOpen(new Set(every ? [] : d.seasons.map((s) => s.season_number)))}>
            {every ? 'Collapse all' : 'Expand all'}
          </Button>
        )
      }
    >
      {d.seasons.length === 0 ? (
        <Empty title="No episodes listed yet" />
      ) : (
        [...d.seasons].reverse().map((s) => <SeasonBlock key={s.id} d={d} s={s} canEdit={canEdit} open={open.has(s.season_number)} onToggle={() => toggle(s.season_number)} coming={coming} />)
      )}
    </Section>
  )
}

type Side = { id: number; title: string } | null

/** Arrows to the titles either side, in title order. */
function Neighbours({ id, tv }: { id: number; tv: boolean }) {
  const q = useQuery({ queryKey: ['neighbours', id], queryFn: () => api.get<{ previous: Side; next: Side }>(`/library/${id}/neighbours`), staleTime: 30_000 })
  const what = tv ? 'series' : 'film'
  // An arrow with nowhere to go leaves its space, so the other does not slide under the pointer.
  const arrow = (side: Side | undefined, name: string, icon: ReactNode) =>
    !side ? (
      <span className="size-9" />
    ) : (
      <Link to={`/library/${side.id}`} aria-label={`${name} ${what}: ${side.title}`} title={`${name} ${what}: ${side.title}`} className="inline-flex size-9 items-center justify-center rounded-full text-muted transition-colors hover:bg-ink/8 hover:text-ink [&_svg]:size-[18px]">
        {icon}
      </Link>
    )
  return (
    <div className="flex h-9 items-center">
      {arrow(q.data?.previous, 'Previous', <ChevronLeft />)}
      {arrow(q.data?.next, 'Next', <ChevronRight />)}
    </div>
  )
}

function EditDrawer({ d, open, onClose }: { d: ItemDetail; open: boolean; onClose: () => void }) {
  const qc = useQueryClient()
  const opts = useLibraryOptions()
  const it = d.item
  const tv = it.media_type === 'tv'
  const [v, setV] = useState({ preset: '', root: '', mode: '', ordering: '', packs: false, specials: false })
  const roots = opts.data?.roots.filter((r) => r.media_type === it.media_type) ?? []
  useEffect(() => {
    if (!open) return
    const cur = roots.find((r) => r.storage_backend_id === it.storage_backend_id && r.path === it.root_path)
    setV({ preset: String(it.preset_id ?? ''), root: cur ? String(cur.id) : '', mode: it.monitor_mode, ordering: it.ordering_type, packs: it.season_packs_first, specials: it.specials_enabled })
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, opts.data])
  const save = useMutation({
    mutationFn: () => {
      const r = roots.find((x) => String(x.id) === v.root)
      const body: Record<string, unknown> = { preset_id: v.preset ? Number(v.preset) : null }
      if (r) Object.assign(body, { storage_backend_id: r.storage_backend_id, root_path: r.path })
      if (tv) {
        Object.assign(body, { ordering_type: v.ordering, season_packs_first: v.packs, specials_enabled: v.specials })
        if (v.mode !== it.monitor_mode) body.monitor_mode = v.mode
      }
      return api.patch(`/library/${it.id}`, body)
    },
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ['item', it.id] })
      void qc.invalidateQueries({ queryKey: ['library'] })
      notify.success('Saved')
      onClose()
    },
    onError: (e) => notify.error(errorMessage(e)),
  })
  return (
    <Drawer
      open={open}
      onClose={onClose}
      title={`Edit ${it.title}`}
      footer={
        <>
          <Button variant="quiet" onClick={onClose}>
            Cancel
          </Button>
          <Button variant="primary" loading={save.isPending} onClick={() => save.mutate()}>
            Save
          </Button>
        </>
      }
    >
      <div className="flex flex-col gap-4">
        <Field label="Quality preset">
          <Select value={v.preset} onChange={(e) => setV({ ...v, preset: e.target.value })}>
            {opts.data?.presets.map((p) => (
              <option key={p.id} value={p.id}>
                {p.name}
              </option>
            ))}
          </Select>
        </Field>
        {roots.length > 0 && (
          <Field label="Save to" hint="Changing this affects future downloads. Existing files stay where they are.">
            <Select value={v.root} onChange={(e) => setV({ ...v, root: e.target.value })}>
              {!v.root && <option value="">Not set</option>}
              {roots.map((r) => (
                <option key={r.id} value={r.id}>
                  {r.backend_name}: {r.path}
                </option>
              ))}
            </Select>
          </Field>
        )}
        {tv && (
          <>
            <Field label="Monitor" hint="Choosing a different rule here resets which episodes are monitored.">
              <Select value={v.mode} onChange={(e) => setV({ ...v, mode: e.target.value })}>
                {opts.data?.monitor_modes.map((m) => (
                  <option key={m} value={m}>
                    {monitorModeNames[m] ?? m}
                  </option>
                ))}
              </Select>
            </Field>
            <Field label="Episode ordering">
              <Select value={v.ordering} onChange={(e) => setV({ ...v, ordering: e.target.value })}>
                {opts.data?.orderings.map((o) => (
                  <option key={o} value={o}>
                    {orderingNames[o] ?? o}
                  </option>
                ))}
              </Select>
            </Field>
            <Toggle checked={v.packs} onChange={(on) => setV({ ...v, packs: on })} label="Prefer season packs" description="Try a whole-season release before single episodes." />
            <Toggle checked={v.specials} onChange={(on) => setV({ ...v, specials: on })} label="Include specials" description="Monitor Season 0 as well." />
          </>
        )}
      </div>
    </Drawer>
  )
}

const Key = ({ children }: { children: string }) => <kbd className="rounded border border-line bg-raised px-1.5 py-0.5 font-mono text-[11px]">{children}</kbd>

/** Going from one title to another starts afresh: nothing left open, nothing half typed. */
export function Item() {
  const id = Number(useParams().id)
  return <TitlePage key={id} id={id} />
}

function TitlePage({ id }: { id: number }) {
  const { can } = useMe()
  const qc = useQueryClient()
  const navigate = useNavigate()
  const canEdit = can('editor')
  const q = useQuery({ queryKey: ['item', id], queryFn: () => api.get<ItemDetail>(`/library/${id}`) })
  const opts = useLibraryOptions()
  const downloads = useDownloads(id)
  const [editing, setEditing] = useState(false)
  const [deleting, setDeleting] = useState(false)
  const [exclude, setExclude] = useState(false)
  const [deleteFiles, setDeleteFiles] = useState(false)
  const refresh = () => {
    void qc.invalidateQueries({ queryKey: ['item', id] })
    void qc.invalidateQueries({ queryKey: ['library'] })
  }
  const patch = useMutation({ mutationFn: (body: unknown) => api.patch(`/library/${id}`, body), onSuccess: refresh, onError: (e) => notify.error(errorMessage(e)) })
  const reload = useMutation({ mutationFn: () => api.post(`/library/${id}/refresh`), onSuccess: () => (refresh(), notify.success('Metadata refreshed')), onError: (e) => notify.error(errorMessage(e)) })
  const remove = useMutation({
    mutationFn: () => api.del(`/library/${id}?exclude=${exclude ? 1 : 0}&delete_files=${deleteFiles ? 1 : 0}`),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ['library'] })
      void qc.invalidateQueries({ queryKey: ['neighbours'] })
      navigate(q.data?.item.media_type === 'tv' ? '/tv' : '/movies')
    },
    onError: (e) => notify.error(errorMessage(e)),
  })

  // The button may be scrolled out of sight when a key is pressed, so a key press says what it did and can be undone.
  const toggleMonitored = (say?: boolean) => {
    if (!q.data || patch.isPending) return
    const on = !q.data.item.monitored
    patch.mutate({ monitored: on }, { onSuccess: () => say && notify.success(on ? 'Monitored' : 'No longer monitored', undefined, { label: 'Undo', onAction: () => patch.mutate({ monitored: !on }) }) })
  }
  const shortcuts = useShortcutsEnabled()
  const hint = (key: string) => (shortcuts ? ` (${key})` : '')
  useShortcuts({ e: () => setEditing(true), m: () => toggleMonitored(true), r: () => !reload.isPending && reload.mutate() }, canEdit && !!q.data)

  if (q.isLoading) {
    return (
      <div className="flex justify-center p-16">
        <Spinner className="size-7" />
      </div>
    )
  }
  if (q.error || !q.data)
    return (
      <>
        <PageTitle title="Not in the library" />
        <Empty title="Not in the library">{q.error ? errorMessage(q.error) : 'This title may have been removed.'}</Empty>
      </>
    )
  const d = q.data
  const it = d.item
  const tv = it.media_type === 'tv'
  const preset = opts.data?.presets.find((p) => p.id === it.preset_id)?.name
  const size = sizeOf(d.files)
  const facts = [
    it.year || null,
    tv ? (it.series_status === 'ended' ? 'Ended' : 'Continuing') : null,
    it.runtime_seconds ? `${fmtDuration(it.runtime_seconds)}${tv ? ' episodes' : ''}` : null,
    ...(it.genres ?? []),
  ].filter(Boolean)
  const { next, last } = airings(d.seasons)
  const airing = (e: Episode) => `${episodeCode(e, it.ordering_type)}, ${fmtIsoDate(e.air_date)}`
  const language = languageOf(it.original_language)
  const folder = canEdit ? folderOf(d) : ''

  return (
    <div>
      <PageTitle title={it.title} />
      <div className="mb-3 flex items-center justify-between gap-3">
        <Link to={tv ? '/tv' : '/movies'} className="inline-flex items-center gap-1.5 text-[13px] font-medium text-muted hover:text-ink">
          <ArrowLeft className="size-4" /> {tv ? 'Series' : 'Films'}
        </Link>
        <Neighbours id={id} tv={tv} />
      </div>
      <div className="relative mb-8 overflow-hidden rounded-3xl border border-line bg-surface">
        {it.backdrop_url && <img src={it.backdrop_url} alt="" className="absolute inset-0 size-full object-cover opacity-25" />}
        <div className="absolute inset-0 bg-linear-to-r from-surface via-surface/85 to-surface/40" />
        <div className="relative flex flex-col gap-6 p-5 sm:flex-row sm:p-7">
          <Poster src={it.poster_url} title={it.title} type={it.media_type} className="w-36 shrink-0 self-start shadow-xl sm:w-44" />
          <div className="min-w-0 flex-1">
            <div className="flex flex-wrap items-center gap-2">
              <StatusBadge status={it.status} monitored={it.monitored} ended={it.series_status === 'ended'} />
              {!it.monitored && (
                <>
                  {/* With nothing here the status badge already says "Unmonitored". */}
                  {it.status !== 'wanted' && <Badge>Not monitored</Badge>}
                  <span className="text-xs text-muted">Marrow is not looking for this.</span>
                </>
              )}
            </div>
            <h1 className="mt-2 text-3xl font-semibold tracking-tight text-balance">{it.title}</h1>
            {it.original_title && it.original_title !== it.title && <p className="mt-0.5 text-sm text-muted">Original title: {it.original_title}</p>}
            <p className="mt-1 text-sm text-muted">{facts.join(' · ')}</p>
            <p className="mt-4 max-w-3xl text-sm leading-relaxed text-pretty text-ink/85">{it.overview || 'No description available.'}</p>
            <dl className="mt-5 grid max-w-3xl grid-cols-2 gap-x-6 gap-y-3 text-[13px] sm:grid-cols-4">
              {next && <Fact label="Next episode">{airing(next)}</Fact>}
              {last && <Fact label="Last aired">{airing(last)}</Fact>}
              <Fact label={tv ? 'First aired' : 'Released'}>{fmtIsoDate(it.release_date) || 'Unknown'}</Fact>
              {!tv && (it.digital_date || it.physical_date) && <Fact label="Home release">{fmtIsoDate(it.digital_date || it.physical_date)}</Fact>}
              <Fact label="On disk">{size > 0 ? fmtBytes(size) : 'Nothing yet'}</Fact>
              {tv && <Fact label="Monitoring">{monitoringLabel(it.monitor_mode, it.specials_enabled, d.seasons, it.series_status === 'ended')}</Fact>}
              <Fact label="Preset">{preset ?? 'None'}</Fact>
              {language && <Fact label="Original language">{language}</Fact>}
              {canEdit && (
                <Fact label="Last searched">
                  <span title={fmtDateTime(it.last_search_at)}>{it.last_search_at ? fmtAgo(it.last_search_at) : 'Not yet'}</span>
                </Fact>
              )}
              {folder && (
                <div className="col-span-full min-w-0">
                  <dt className="text-muted">Folder</dt>
                  <dd className="flex items-center gap-1">
                    <span className="min-w-0 font-mono text-xs break-all">{folder}</span>
                    <CopyButton text={folder} label="Copy the folder" />
                  </dd>
                </div>
              )}
            </dl>
            <div className="mt-3">
              <OutsideLinks item={it} />
            </div>
            <div className="mt-6 flex flex-wrap items-center gap-2.5">
              {itemSlots.actions?.(d)}
              {canEdit && (
                <>
                  <Button icon={it.monitored ? <Bookmark className="fill-current" /> : <BookmarkX />} title={(it.monitored ? 'Stop monitoring' : 'Start monitoring') + hint('M')} aria-keyshortcuts={shortcuts ? 'm' : undefined} onClick={() => toggleMonitored()}>
                    {it.monitored ? 'Monitored' : 'Not monitored'}
                  </Button>
                  <Button icon={<Settings2 />} title={`Edit${hint('E')}`} aria-keyshortcuts={shortcuts ? 'e' : undefined} onClick={() => setEditing(true)}>
                    Edit
                  </Button>
                  <IconButton label="Refresh metadata" title={`Refresh metadata${hint('R')}`} aria-keyshortcuts={shortcuts ? 'r' : undefined} onClick={() => reload.mutate()} disabled={reload.isPending}>
                    <RefreshCw className={cx(reload.isPending && 'animate-spin')} />
                  </IconButton>
                  <IconButton label="Remove from library" onClick={() => setDeleting(true)}>
                    <Trash2 />
                  </IconButton>
                </>
              )}
            </div>
          </div>
        </div>
      </div>

      <Downloads d={d} list={downloads} actions={(q) => itemSlots.downloadActions?.(d, q)} />

      {itemSlots.below?.(d)}

      {tv && <Seasons d={d} canEdit={canEdit} downloads={downloads} />}

      {!tv && d.files.length > 0 && (
        <Section title="Files">
          <Panel className="divide-y divide-line">
            {d.files.map((f) => (
              <div key={f.id} className="flex items-center gap-3 p-3.5">
                <div className="min-w-0 flex-1">
                  <p className="truncate font-mono text-xs">{f.storage_key}</p>
                  <p className="mt-0.5 text-xs text-muted">{fileSummary(f)}</p>
                  <FileOrigin f={f} />
                </div>
                {itemSlots.fileActions?.(d, f)}
              </div>
            ))}
          </Panel>
        </Section>
      )}

      {canEdit && (
        <p className="mb-4 text-xs text-muted pointer-coarse:hidden">
          {shortcuts ? (
            <>
              Keyboard shortcuts: <Key>E</Key> to edit, <Key>M</Key> to monitor or stop, <Key>R</Key> to refresh.
            </>
          ) : (
            'Keyboard shortcuts are off.'
          )}{' '}
          <Link to="/settings/account" className="underline hover:text-ink">
            {shortcuts ? 'Turn them off in Settings' : 'Turn them on in Settings'}
          </Link>
        </p>
      )}

      <EditDrawer d={d} open={editing} onClose={() => setEditing(false)} />
      <Modal
        open={deleting}
        onClose={() => setDeleting(false)}
        title={`Remove ${it.title}?`}
        footer={
          <>
            <Button variant="quiet" onClick={() => setDeleting(false)}>
              Keep it
            </Button>
            <Button variant="danger" loading={remove.isPending} onClick={() => remove.mutate()}>
              Remove
            </Button>
          </>
        }
      >
        <div className="flex flex-col gap-3">
          <p className="text-sm text-muted">It will no longer be monitored or shown in the library.</p>
          {d.files.length > 0 && <Checkbox checked={deleteFiles} onChange={setDeleteFiles} label={`Also move its ${d.files.length === 1 ? 'file' : `${d.files.length} files`} to the trash`} />}
          <Checkbox checked={exclude} onChange={setExclude} label="Add to exclusions so lists do not bring it back" />
        </div>
      </Modal>
    </div>
  )
}
