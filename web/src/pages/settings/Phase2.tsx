import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Play, RefreshCw } from 'lucide-react'
import { useEffect, useState } from 'react'

import { api, errorMessage } from '@/lib/api'
import { fmtAgo, fmtIn } from '@/lib/format'
import { monitorModeNames, type Tile } from '@/lib/types'
import { Badge, Button, ErrorNote, Field, IconButton, Input, Panel, Section, Spinner, Toggle } from '@/ui/kit'
import { useLibraryOptions } from '@/ui/media'
import { ResourceManager, type FieldDef, type ResourceDef, type Row, type Values } from '@/ui/resource'
import { notify } from '@/ui/toast'

// ------------------------------------------------------------ portal tiles

const roleOptions = [
  { value: 'viewer', label: 'Everyone' },
  { value: 'requester', label: 'Requesters and above' },
  { value: 'editor', label: 'Editors and above' },
  { value: 'admin', label: 'Admins only' },
]

const tileDef: ResourceDef<Tile & Row> = {
  path: '/portal/tiles',
  queryKey: 'portal-tiles',
  noun: 'tile',
  emptyTitle: 'No tiles yet',
  empty: 'Add the web pages you use every day: Plex, Jellyfin, a download client, your router.',
  header: 'With services switched on, tiles appear on the home page with a live health badge.',
  fields: [
    { key: 'title', label: 'Name', required: true, placeholder: 'Plex' },
    { key: 'url', label: 'Address', type: 'url', required: true, placeholder: 'http://192.168.1.10:32400/web' },
    { key: 'embed', label: 'Open inside Marrow', type: 'toggle', hint: 'Shows the service in a tab here. Some services refuse to be embedded; leave this off for those.' },
    { key: 'category', label: 'Group', placeholder: 'Media', hint: 'Optional. Tiles with the same group sit together.' },
    { key: 'min_role', label: 'Who can see it', type: 'select', options: roleOptions, default: 'viewer' },
    { key: 'icon', label: 'Icon', advanced: true, placeholder: 'https://.../icon.png', hint: 'An image address, or one or two characters. Blank uses the first letter.' },
    { key: 'health_url', label: 'Health check address', type: 'url', advanced: true, hint: 'Blank checks the main address. Any answer below 500 counts as up.' },
    { key: 'position', label: 'Order', type: 'number', advanced: true, default: 0, hint: 'Lower numbers come first.' },
  ],
  columns: [
    { label: 'Name', render: (t) => <span className="font-medium">{t.title}</span> },
    { label: 'Address', render: (t) => <span className="font-mono text-xs text-muted">{t.url}</span>, className: 'max-w-xs truncate' },
    { label: 'Opens', render: (t) => (t.embed ? 'In Marrow' : 'New tab') },
    { label: 'Health', render: (t) => <Badge tone={t.health_status === 'up' ? 'good' : t.health_status === 'down' ? 'bad' : 'neutral'}>{t.health_status === 'up' ? `Up · ${t.health_latency_ms} ms` : t.health_status === 'down' ? 'Down' : 'Unknown'}</Badge> },
  ],
}

export function PortalSettings() {
  const qc = useQueryClient()
  const q = useQuery({ queryKey: ['portal-settings'], queryFn: () => api.get<{ enabled: boolean }>('/portal/settings') })
  const save = useMutation({
    mutationFn: (enabled: boolean) => api.put<{ enabled: boolean }>('/portal/settings', { enabled }),
    onSuccess: (d) => {
      qc.setQueryData(['portal-settings'], d)
      notify.success(d.enabled ? 'Services are on the home page' : 'Services are hidden')
    },
    onError: (e) => notify.error('Could not save', errorMessage(e)),
  })
  return (
    <>
      <Panel className="mb-6 px-5 py-4">
        <Toggle checked={q.data?.enabled === true} disabled={q.isLoading || save.isPending} onChange={(on) => save.mutate(on)} label="Show services on the home page" description="A Services section with these tiles, for everyone who may see them. Off, the home page leaves it out." />
      </Panel>
      <ResourceManager def={tileDef} />
    </>
  )
}

// ------------------------------------------------------------ import lists

type ImportList = Row & { name: string; kind: string; media_type: string; enabled: boolean; last_sync_at: number | null; last_error: string; last_added: number; last_seen: number }

const kindNames: Record<string, string> = { imdb: 'IMDb list', tmdb: 'TMDB', trakt: 'Trakt', plex_watchlist: 'Plex Watchlist', rss: 'RSS feed' }
const is = (kind: string) => (v: Values) => v.kind === kind

function SyncButton({ list, refresh }: { list: ImportList; refresh: () => void }) {
  const sync = useMutation({
    mutationFn: () => api.post<{ seen: number; added: number; excluded: number; unmatched: number }>(`/import-lists/${list.id}/sync`),
    onSuccess: (r) => {
      notify.success(`${list.name}: ${r.added} added from ${r.seen}${r.unmatched ? `, ${r.unmatched} not matched` : ''}`)
      refresh()
    },
    onError: (e) => (notify.error(errorMessage(e)), refresh()),
  })
  return (
    <IconButton label="Sync now" onClick={() => sync.mutate()} disabled={sync.isPending}>
      <RefreshCw className={sync.isPending ? 'animate-spin' : ''} />
    </IconButton>
  )
}

export function Lists() {
  const opts = useLibraryOptions()
  const presets = [{ value: '', label: 'Default preset' }, ...(opts.data?.presets.map((p) => ({ value: p.id, label: p.name })) ?? [])]
  const fields: FieldDef[] = [
    { key: 'name', label: 'Name', required: true },
    { key: 'kind', label: 'Source', type: 'select', default: 'imdb', options: Object.entries(kindNames).map(([value, label]) => ({ value, label })) },
    { key: 'media_type', label: 'Adds', type: 'select', default: 'movie', options: [{ value: 'movie', label: 'Films' }, { value: 'tv', label: 'Series' }] },
    { key: 'list_id', label: 'List id', config: true, showIf: is('imdb'), placeholder: 'ls012345678', hint: 'From the list address on IMDb. Use ur... for a watchlist. The list must be public.' },
    { key: 'source', label: 'What', type: 'select', config: true, showIf: is('tmdb'), default: 'list', options: [{ value: 'list', label: 'A TMDB list' }, { value: 'popular', label: 'Popular' }, { value: 'trending', label: 'Trending this week' }, { value: 'upcoming', label: 'Upcoming' }] },
    { key: 'list_id', label: 'TMDB list id', config: true, showIf: (v) => v.kind === 'tmdb' && (v.source ?? 'list') === 'list', placeholder: '8136', hint: 'The number in the list address.' },
    { key: 'client_id', label: 'Trakt client id', type: 'password', config: true, showIf: is('trakt'), hint: 'Create an API app at trakt.tv/oauth/applications and paste its client id.' },
    { key: 'username', label: 'Trakt username', config: true, showIf: is('trakt') },
    { key: 'list', label: 'List', config: true, showIf: is('trakt'), default: 'watchlist', hint: 'watchlist, or the slug of a public list.' },
    { key: 'token', label: 'Plex token', type: 'password', config: true, showIf: is('plex_watchlist'), hint: 'Your X-Plex-Token. Everything on your Plex Watchlist is added.' },
    { key: 'url', label: 'Feed address', type: 'url', config: true, showIf: is('rss'), placeholder: 'https://example.org/feed.xml', hint: 'Items are matched by IMDb id where present, otherwise by title.' },
    { key: 'preset_id', label: 'Quality preset', type: 'select', nullable: true, options: presets, default: '' },
    { key: 'monitor_mode', label: 'Monitor', type: 'select', default: 'all', showIf: (v) => v.media_type === 'tv', options: Object.entries(monitorModeNames).map(([value, label]) => ({ value, label })) },
    { key: 'search_on_add', label: 'Search as soon as something is added', type: 'toggle', default: true },
    { key: 'enabled', label: 'Sync automatically', type: 'toggle', default: true },
    { key: 'interval_minutes', label: 'Sync every (minutes)', type: 'number', default: 360, advanced: true, hint: 'At least 15.' },
  ]
  const def: ResourceDef<ImportList> = {
    path: '/import-lists',
    queryKey: 'import-lists',
    noun: 'list',
    emptyTitle: 'No import lists',
    empty: 'Connect a watchlist and anything you add to it turns up in your library on its own.',
    header: 'Titles on the exclusion list below are never added.',
    fields,
    beforeSave: (v) => {
      const preset = v.preset_id
      if (preset === '') v.preset_id = null
      return null
    },
    columns: [
      { label: 'Name', render: (l) => <span className="font-medium">{l.name}</span> },
      { label: 'Source', render: (l) => `${kindNames[l.kind] ?? l.kind} · ${l.media_type === 'tv' ? 'series' : 'films'}` },
      {
        label: 'Last sync',
        render: (l) =>
          l.last_error ? (
            <span className="text-bad" title={l.last_error}>
              Failed: {l.last_error}
            </span>
          ) : l.last_sync_at ? (
            `${fmtAgo(l.last_sync_at)} · ${l.last_seen} seen, ${l.last_added} added`
          ) : (
            'Not yet'
          ),
        className: 'max-w-sm truncate',
      },
      { label: 'Status', render: (l) => <Badge tone={l.enabled ? 'good' : 'neutral'}>{l.enabled ? 'On' : 'Paused'}</Badge> },
    ],
    rowActions: (l, refresh) => <SyncButton list={l} refresh={refresh} />,
  }
  const exclusions: ResourceDef<Row> = {
    path: '/exclusions',
    queryKey: 'exclusions',
    noun: 'exclusion',
    emptyTitle: 'Nothing excluded',
    empty: 'Remove a title from the library with "add to exclusions" ticked and it lands here.',
    fields: [
      { key: 'title', label: 'Title', required: true },
      { key: 'media_type', label: 'Type', type: 'select', default: 'movie', options: [{ value: 'movie', label: 'Film' }, { value: 'tv', label: 'Series' }] },
      { key: 'tmdb_id', label: 'TMDB id', type: 'number', required: true, hint: 'The number in the title address on themoviedb.org.' },
      { key: 'year', label: 'Year', type: 'number', default: '' },
      { key: 'reason', label: 'Reason' },
    ],
    columns: [
      { label: 'Title', render: (r) => <span className="font-medium">{`${r.title}${r.year ? ` (${r.year})` : ''}`}</span> },
      { label: 'Type', render: (r) => (r.media_type === 'tv' ? 'Series' : 'Film') },
      { label: 'Reason', render: (r) => <span className="text-muted">{String(r.reason ?? '')}</span> },
    ],
  }
  return (
    <div>
      <Section title="Import lists">
        <ResourceManager def={def} />
      </Section>
      <Section title="Exclusions" description="Titles that lists and requests may not add.">
        <ResourceManager def={exclusions} />
      </Section>
    </div>
  )
}

// --------------------------------------------------------- request settings

type RequestConfig = { default_quota: number; default_quota_days: number; auto_approve_all: boolean }

export function RequestSettings() {
  const qc = useQueryClient()
  const q = useQuery({ queryKey: ['settings', 'requests'], queryFn: () => api.get<RequestConfig>('/settings/requests') })
  const [v, setV] = useState<RequestConfig | null>(null)
  useEffect(() => {
    if (q.data) setV(q.data)
  }, [q.data])
  const save = useMutation({
    mutationFn: () => api.put<RequestConfig>('/settings/requests', v),
    onSuccess: (d) => (qc.setQueryData(['settings', 'requests'], d), void qc.invalidateQueries({ queryKey: ['quota'] }), notify.success('Request rules saved')),
    onError: (e) => notify.error(errorMessage(e)),
  })
  if (!v) return q.error ? <ErrorNote>{errorMessage(q.error)}</ErrorNote> : <Spinner />
  return (
    <div className="max-w-2xl">
      <Section title="Request rules" description="Requesters ask; editors and admins approve. Per-person limits are under Users.">
        <Panel className="flex flex-col gap-4 p-5">
          <div className="grid gap-4 sm:grid-cols-2">
            <Field label="Requests allowed" hint="Per person. 0 means no limit.">
              <Input type="number" min={0} value={v.default_quota} onChange={(e) => setV({ ...v, default_quota: Number(e.target.value) })} />
            </Field>
            <Field label="Every (days)">
              <Input type="number" min={1} max={365} value={v.default_quota_days} onChange={(e) => setV({ ...v, default_quota_days: Number(e.target.value) })} />
            </Field>
          </div>
          <Toggle checked={v.auto_approve_all} onChange={(on) => setV({ ...v, auto_approve_all: on })} label="Approve everything automatically" description="Requests go straight into the library, still counted against each person's limit." />
          <div>
            <Button variant="primary" loading={save.isPending} onClick={() => save.mutate()}>
              Save
            </Button>
          </div>
        </Panel>
      </Section>
    </div>
  )
}

// -------------------------------------------------------------------- tasks

type Task = { name: string; label: string; running: boolean; last_run: number; last_ms: number; next_run: number; failures: number; last_error: string; schedule: string }

export function Tasks() {
  const qc = useQueryClient()
  const q = useQuery({ queryKey: ['tasks'], queryFn: () => api.get<Task[]>('/tasks'), refetchInterval: 5000 })
  const run = useMutation({
    mutationFn: (name: string) => api.post(`/tasks/${encodeURIComponent(name)}/run`),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ['tasks'] }),
    onError: (e) => notify.error(errorMessage(e)),
  })
  if (q.isLoading) return <Spinner />
  if (q.error) return <ErrorNote>{errorMessage(q.error)}</ErrorNote>
  return (
    <Panel className="overflow-x-auto">
      <table className="data">
        <thead>
          <tr>
            <th>Task</th>
            <th>Schedule</th>
            <th>Last run</th>
            <th>Next</th>
            <th>State</th>
            <th />
          </tr>
        </thead>
        <tbody>
          {q.data?.map((t) => (
            <tr key={t.name}>
              <td className="font-medium">{t.label}</td>
              <td className="text-muted">{t.schedule}</td>
              <td className="text-muted">{t.last_run ? `${fmtAgo(t.last_run)} · ${t.last_ms < 1000 ? `${t.last_ms} ms` : `${(t.last_ms / 1000).toFixed(1)} s`}` : 'Not yet'}</td>
              <td className="text-muted">{t.running ? '' : fmtIn(t.next_run)}</td>
              <td>
                {t.running ? <Badge tone="accent">Running</Badge> : t.failures > 0 ? <Badge tone="bad">Failed{t.failures > 1 ? ` ×${t.failures}` : ''}</Badge> : <Badge tone="good">OK</Badge>}
                {t.last_error && <p className="mt-1 max-w-xs truncate text-xs text-bad" title={t.last_error}>{t.last_error}</p>}
              </td>
              <td className="text-right">
                <IconButton label={`Run ${t.label} now`} disabled={t.running} onClick={() => run.mutate(t.name)}>
                  <Play />
                </IconButton>
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </Panel>
  )
}
