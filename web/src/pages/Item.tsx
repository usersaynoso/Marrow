import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { ArrowLeft, Bookmark, BookmarkX, ChevronDown, RefreshCw, Settings2, Trash2 } from 'lucide-react'
import { useEffect, useState, type ReactNode } from 'react'
import { Link, useNavigate, useParams } from 'react-router'

import { api, errorMessage } from '@/lib/api'
import { fmtBytes, fmtDateTime, fmtDuration, fmtIsoDate, pad2 } from '@/lib/format'
import { useMe } from '@/lib/session'
import { monitorModeNames, orderingNames, type Episode, type ItemDetail, type Season } from '@/lib/types'
import { Badge, Button, Checkbox, Empty, ErrorNote, Field, IconButton, Panel, Section, Select, Spinner, Toggle, cx } from '@/ui/kit'
import { PageTitle } from '@/ui/title'
import { Poster, StatusBadge, useLibraryOptions } from '@/ui/media'
import { Drawer, Modal } from '@/ui/overlay'
import { notify } from '@/ui/toast'

/** Extra controls other features hang off an item (search, play, subtitles). */
export type ItemSlots = {
  actions?: (d: ItemDetail) => ReactNode
  episodeActions?: (d: ItemDetail, e: Episode) => ReactNode
  seasonActions?: (d: ItemDetail, s: Season) => ReactNode
  fileActions?: (d: ItemDetail, f: ItemDetail['files'][number]) => ReactNode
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

function episodeCode(e: Episode, ordering: string) {
  if (ordering === 'absolute' && e.absolute_number) return `#${e.absolute_number}`
  if (ordering === 'dvd' && e.dvd_season != null && e.dvd_episode != null) return `S${pad2(e.dvd_season)}E${pad2(e.dvd_episode)}`
  return `S${pad2(e.season_number)}E${pad2(e.episode_number)}`
}

function SeasonBlock({ d, s, canEdit, defaultOpen }: { d: ItemDetail; s: Season; canEdit: boolean; defaultOpen: boolean }) {
  const qc = useQueryClient()
  const [open, setOpen] = useState(defaultOpen)
  const id = d.item.id
  const refresh = () => void qc.invalidateQueries({ queryKey: ['item', id] })
  const season = useMutation({ mutationFn: (on: boolean) => api.put(`/library/${id}/seasons/${s.season_number}`, { monitored: on }), onSuccess: refresh, onError: (e) => notify.error(errorMessage(e)) })
  const episode = useMutation({ mutationFn: ({ ep, on }: { ep: number; on: boolean }) => api.put(`/library/${id}/episodes`, { ids: [ep], monitored: on }), onSuccess: refresh, onError: (e) => notify.error(errorMessage(e)) })
  const have = s.episodes.filter((e) => e.status === 'available').length
  const filesByEp = new Map(d.files.filter((f) => f.episode_id).map((f) => [f.episode_id, f]))
  return (
    <Panel className="mb-3 overflow-hidden">
      <div className="flex items-center gap-3 p-3">
        <button type="button" aria-expanded={open} onClick={() => setOpen(!open)} className="flex min-w-0 flex-1 items-center gap-3 text-left">
          <ChevronDown className={cx('size-4 shrink-0 text-muted transition-transform', !open && '-rotate-90')} />
          <span className="truncate text-sm font-semibold">{s.season_number === 0 ? 'Specials' : s.title || `Season ${s.season_number}`}</span>
          <span className="shrink-0 text-xs text-muted">
            {have}/{s.episodes.length}
          </span>
        </button>
        {itemSlots.seasonActions?.(d, s)}
        {canEdit && (
          <IconButton label={s.monitored ? 'Stop monitoring this season' : 'Monitor this season'} onClick={() => season.mutate(!s.monitored)}>
            {s.monitored ? <Bookmark className="fill-current text-accent" /> : <BookmarkX />}
          </IconButton>
        )}
      </div>
      {open && (
        <ul className="divide-y divide-line border-t border-line">
          {s.episodes.map((e) => {
            const f = filesByEp.get(e.id)
            return (
              <li key={e.id} className="flex items-center gap-3 px-3 py-2.5">
                {canEdit ? (
                  <Checkbox checked={e.monitored} onChange={(on) => episode.mutate({ ep: e.id, on })} label={<span className="sr-only">Monitor {episodeCode(e, 'aired')}</span>} />
                ) : (
                  <span className="w-4" />
                )}
                <span className="w-16 shrink-0 font-mono text-xs text-muted">{episodeCode(e, d.item.ordering_type)}</span>
                <div className="min-w-0 flex-1">
                  <p className="truncate text-[13px] font-medium">{e.title || 'To be announced'}</p>
                  <p className="truncate text-xs text-muted">
                    {e.air_date ? fmtIsoDate(e.air_date) : 'No air date yet'}
                    {f && ` · ${f.resolution ? `${f.resolution}p ` : ''}${f.source} · ${fmtBytes(f.size_bytes)}`}
                  </p>
                </div>
                {itemSlots.episodeActions?.(d, e)}
                {e.status === 'available' ? <Badge tone="good">On disk</Badge> : e.status === 'unreleased' ? <Badge>Not aired</Badge> : e.monitored ? <Badge tone="warn">Wanted</Badge> : <Badge>Skipped</Badge>}
              </li>
            )
          })}
        </ul>
      )}
    </Panel>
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

export function Item() {
  const id = Number(useParams().id)
  const { can } = useMe()
  const qc = useQueryClient()
  const navigate = useNavigate()
  const canEdit = can('editor')
  const q = useQuery({ queryKey: ['item', id], queryFn: () => api.get<ItemDetail>(`/library/${id}`) })
  const opts = useLibraryOptions()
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
      navigate(q.data?.item.media_type === 'tv' ? '/tv' : '/movies')
    },
    onError: (e) => notify.error(errorMessage(e)),
  })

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
  const size = d.files.reduce((n, f) => n + f.size_bytes, 0)
  const facts = [
    it.year || null,
    tv ? (it.series_status === 'ended' ? 'Ended' : 'Continuing') : null,
    it.runtime_seconds ? `${fmtDuration(it.runtime_seconds)}${tv ? ' episodes' : ''}` : null,
    ...(it.genres ?? []).slice(0, 3),
  ].filter(Boolean)
  const lastSeason = [...d.seasons].reverse().find((s) => s.season_number > 0)

  return (
    <div>
      <PageTitle title={it.title} />
      <Link to={tv ? '/tv' : '/movies'} className="mb-4 inline-flex items-center gap-1.5 text-[13px] font-medium text-muted hover:text-ink">
        <ArrowLeft className="size-4" /> {tv ? 'Series' : 'Films'}
      </Link>
      <div className="relative mb-8 overflow-hidden rounded-3xl border border-line bg-surface">
        {it.backdrop_url && <img src={it.backdrop_url} alt="" className="absolute inset-0 size-full object-cover opacity-25" />}
        <div className="absolute inset-0 bg-linear-to-r from-surface via-surface/85 to-surface/40" />
        <div className="relative flex flex-col gap-6 p-5 sm:flex-row sm:p-7">
          <Poster src={it.poster_url} title={it.title} type={it.media_type} className="w-36 shrink-0 self-start shadow-xl sm:w-44" />
          <div className="min-w-0 flex-1">
            <div className="flex flex-wrap items-center gap-2">
              <StatusBadge status={it.status} ended={it.series_status === 'ended'} />
              {!it.monitored && <Badge>Not monitored</Badge>}
            </div>
            <h1 className="mt-2 text-3xl font-semibold tracking-tight text-balance">{it.title}</h1>
            <p className="mt-1 text-sm text-muted">{facts.join(' · ')}</p>
            <p className="mt-4 max-w-3xl text-sm leading-relaxed text-pretty text-ink/85">{it.overview || 'No description available.'}</p>
            <dl className="mt-5 grid max-w-3xl grid-cols-2 gap-x-6 gap-y-3 text-[13px] sm:grid-cols-4">
              <div>
                <dt className="text-muted">Preset</dt>
                <dd className="font-medium">{preset ?? 'None'}</dd>
              </div>
              <div>
                <dt className="text-muted">{tv ? 'First aired' : 'Released'}</dt>
                <dd className="font-medium">{fmtIsoDate(it.release_date) || 'Unknown'}</dd>
              </div>
              {!tv && (it.digital_date || it.physical_date) && (
                <div>
                  <dt className="text-muted">Home release</dt>
                  <dd className="font-medium">{fmtIsoDate(it.digital_date || it.physical_date)}</dd>
                </div>
              )}
              <div>
                <dt className="text-muted">On disk</dt>
                <dd className="font-medium">{size > 0 ? fmtBytes(size) : 'Nothing yet'}</dd>
              </div>
              {tv && (
                <div>
                  <dt className="text-muted">Monitoring</dt>
                  <dd className="font-medium">{monitoringLabel(it.monitor_mode, it.specials_enabled, d.seasons, it.series_status === 'ended')}</dd>
                </div>
              )}
            </dl>
            <div className="mt-6 flex flex-wrap items-center gap-2.5">
              {itemSlots.actions?.(d)}
              {canEdit && (
                <>
                  <Button icon={it.monitored ? <Bookmark className="fill-current" /> : <BookmarkX />} onClick={() => patch.mutate({ monitored: !it.monitored })}>
                    {it.monitored ? 'Monitored' : 'Not monitored'}
                  </Button>
                  <Button icon={<Settings2 />} onClick={() => setEditing(true)}>
                    Edit
                  </Button>
                  <IconButton label="Refresh metadata" onClick={() => reload.mutate()} disabled={reload.isPending}>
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

      {itemSlots.below?.(d)}

      {tv && (
        <Section title="Episodes">
          {d.seasons.length === 0 ? (
            <Empty title="No episodes listed yet" />
          ) : (
            [...d.seasons].reverse().map((s) => <SeasonBlock key={s.id} d={d} s={s} canEdit={canEdit} defaultOpen={s.id === lastSeason?.id && d.seasons.length <= 12} />)
          )}
        </Section>
      )}

      {!tv && d.files.length > 0 && (
        <Section title="Files">
          <Panel className="divide-y divide-line">
            {d.files.map((f) => (
              <div key={f.id} className="flex items-center gap-3 p-3.5">
                <div className="min-w-0 flex-1">
                  <p className="truncate font-mono text-xs">{f.storage_key}</p>
                  <p className="mt-0.5 text-xs text-muted">{[f.resolution ? `${f.resolution}p` : '', f.source, f.codec, f.audio_codec, f.release_group, fmtBytes(f.size_bytes)].filter(Boolean).join(' · ')}</p>
                </div>
                {itemSlots.fileActions?.(d, f)}
              </div>
            ))}
          </Panel>
        </Section>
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
