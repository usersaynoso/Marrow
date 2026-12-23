import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Check, PlugZap, Plus, RotateCcw, X } from 'lucide-react'
import { useEffect, useMemo, useRef, useState } from 'react'

import { api, errorMessage } from '@/lib/api'
import { fmtAgo, fmtIn } from '@/lib/format'
import { languageName, languages } from '@/lib/types'
import { Badge, Button, ErrorNote, Field, IconButton, Input, Note, Panel, Section, Select, Slider, Spinner, Toggle } from '@/ui/kit'
import { ResourceManager, type FieldDef, type ResourceDef, type Row, type Values } from '@/ui/resource'
import { notify } from '@/ui/toast'

/** A Test button for a drawer: posts the form as it stands. */
function TestButton({ path, body }: { path: string; body: Values }) {
  const test = useMutation({
    mutationFn: () => api.post(path, body),
    onSuccess: () => notify.success('It works', 'Marrow connected and signed in.'),
    onError: (e) => notify.error('That did not work', errorMessage(e)),
  })
  return (
    <Button variant="glass" icon={<PlugZap />} loading={test.isPending} onClick={() => test.mutate()} className="mr-auto">
      Test
    </Button>
  )
}

// ----------------------------------------------------------------- indexers

type Indexer = Row & { name: string; protocol: string; url: string; enabled: boolean; priority: number; failure_count: number; backoff_until: number | null; last_error: string; last_rss_at: number | null }
type DefSetting = { name: string; type: string; label: string; default: string; options?: Record<string, string> }

const protocolNames: Record<string, string> = { torznab: 'Torznab', newznab: 'Newznab', cardigann: 'Cardigann definition' }

const indexerBase: FieldDef[] = [
  { key: 'name', label: 'Name', required: true },
  { key: 'protocol', label: 'Type', type: 'select', default: 'torznab', options: Object.entries(protocolNames).map(([value, label]) => ({ value, label })), hint: (v) => (v.protocol === 'cardigann' ? 'For a tracker with no API: paste its Cardigann YAML definition below.' : 'Works with Prowlarr, Jackett, NZBHydra and any indexer with this API.') },
  { key: 'url', label: 'Address', type: 'url', placeholder: 'http://localhost:9696/1/api', hint: (v) => (v.protocol === 'cardigann' ? 'Optional. Blank uses the first site link in the definition.' : 'The API address, usually ending in /api.') },
  { key: 'api_key', label: 'API key', type: 'password', config: true, showIf: (v) => v.protocol !== 'cardigann' },
  { key: 'definition_yaml', label: 'Definition (YAML)', type: 'textarea', showIf: (v) => v.protocol === 'cardigann', placeholder: 'id: example\nname: Example\nlinks:\n  - https://example.org/\n...' },
]
const indexerTail: FieldDef[] = [
  { key: 'enabled', label: 'Enabled', type: 'toggle', default: true },
  { key: 'categories', label: 'Categories', advanced: true, placeholder: '2000, 5000', hint: 'Newznab category numbers. Blank searches Films (2000) and TV (5000).', showIf: (v) => v.protocol !== 'cardigann' },
  { key: 'priority', label: 'Priority', type: 'number', default: 25, advanced: true, hint: 'Lower wins a tie between equal releases.' },
  { key: 'search_enabled', label: 'Use for searches', type: 'toggle', default: true, advanced: true },
  { key: 'rss_enabled', label: 'Read its feed for new releases', type: 'toggle', default: true, advanced: true },
  { key: 'rss_interval_minutes', label: 'Feed interval (minutes)', type: 'number', default: 20, advanced: true, hint: 'At least 5.' },
  { key: 'cron_override', label: 'Feed schedule (cron)', advanced: true, placeholder: '*/30 * * * *', hint: 'Optional five-field cron expression. Replaces the interval.' },
  { key: 'rate_limit_rpm', label: 'Requests a minute', type: 'number', default: 30, advanced: true, hint: 'Marrow never asks faster than this. 0 means no limit.' },
  { key: 'flaresolverr_url', label: 'FlareSolverr address', type: 'url', advanced: true, placeholder: 'http://localhost:8191', hint: 'Only for sites behind an anti-bot page. Byparr works too.', showIf: (v) => v.protocol === 'cardigann' },
]

function ResetButton({ row, refresh }: { row: Indexer; refresh: () => void }) {
  const reset = useMutation({ mutationFn: () => api.post(`/indexers/${row.id}/reset`), onSuccess: refresh, onError: (e) => notify.error(errorMessage(e)) })
  if (!row.failure_count) return null
  return (
    <IconButton label="Try again now" onClick={() => reset.mutate()}>
      <RotateCcw />
    </IconButton>
  )
}

type Builtin = { id: string; name: string; description: string; url: string; definition_yaml: string }

/** Well-known public indexers, added with one click. */
function ReadyMade() {
  const qc = useQueryClient()
  const catalogue = useQuery({ queryKey: ['indexers', 'catalogue'], queryFn: () => api.get<Builtin[]>('/indexers/catalogue') })
  const mine = useQuery({ queryKey: ['indexers'], queryFn: () => api.get<(Indexer & { definition_yaml?: string })[]>('/indexers') })
  const add = useMutation({
    mutationFn: (b: Builtin) =>
      api.post('/indexers', {
        name: b.name,
        protocol: 'cardigann',
        url: '',
        definition_yaml: b.definition_yaml,
        enabled: true,
        priority: 25,
        search_enabled: true,
        rss_enabled: true,
        rss_interval_minutes: 20,
        cron_override: '',
        rate_limit_rpm: 30,
        flaresolverr_url: '',
      }),
    onSuccess: (_, b) => {
      void qc.invalidateQueries({ queryKey: ['indexers'] })
      notify.success(`${b.name} added`, 'It is switched on and will be used for searches.')
    },
    onError: (e) => notify.error('Could not add it', errorMessage(e)),
  })
  if (!catalogue.data?.length) return null
  const has = (b: Builtin) => (mine.data ?? []).some((r) => r.name === b.name || (r.definition_yaml ?? '').startsWith(`id: ${b.id}\n`))
  return (
    <Section title="Ready-made indexers" description="Public torrent sites Marrow already knows how to search. No address or key needed.">
      <Panel className="divide-y divide-line">
        {catalogue.data.map((b) => (
          <div key={b.id} className="flex items-center gap-4 px-5 py-3">
            <div className="min-w-0 flex-1">
              <p className="text-sm font-medium">{b.name}</p>
              <p className="truncate text-[13px] text-muted">{b.description}</p>
            </div>
            {has(b) ? (
              <Badge tone="good">
                <Check className="mr-1 inline size-3.5" />
                Added
              </Badge>
            ) : (
              <Button size="sm" icon={<Plus />} loading={add.isPending && add.variables?.id === b.id} onClick={() => add.mutate(b)} aria-label={`Add ${b.name}`}>
                Add
              </Button>
            )}
          </div>
        ))}
      </Panel>
    </Section>
  )
}

export function Indexers() {
  const [yaml, setYaml] = useState('')
  const [settings, setSettings] = useState<DefSetting[]>([])
  const [defError, setDefError] = useState<string | null>(null)
  const timer = useRef<ReturnType<typeof setTimeout>>(undefined)
  // Reading the definition tells the form what the tracker needs.
  useEffect(() => {
    clearTimeout(timer.current)
    if (!yaml.trim()) {
      setSettings([])
      setDefError(null)
      return
    }
    timer.current = setTimeout(() => {
      api
        .post<{ settings: DefSetting[] }>('/indexers/definition', { yaml })
        .then((d) => (setSettings(d.settings ?? []), setDefError(null)))
        .catch((e) => (setSettings([]), setDefError(errorMessage(e))))
    }, 500)
    return () => clearTimeout(timer.current)
  }, [yaml])

  const def = useMemo<ResourceDef<Indexer>>(() => {
    const extra: FieldDef[] = settings
      .filter((s) => !s.type.startsWith('info'))
      .map((s) => ({
        key: s.name,
        label: s.label || s.name,
        config: true,
        default: s.type === 'checkbox' ? s.default === 'true' : (s.default ?? ''),
        type: s.type === 'password' ? 'password' : s.type === 'checkbox' ? 'toggle' : s.type === 'select' ? 'select' : 'text',
        options: s.options ? Object.entries(s.options).map(([value, label]) => ({ value, label })) : undefined,
        showIf: (v: Values) => v.protocol === 'cardigann',
      }))
    return {
      path: '/indexers',
      queryKey: 'indexers',
      noun: 'indexer',
      emptyTitle: 'No indexers yet',
      empty: 'Indexers are where Marrow looks for releases. Add your Prowlarr or Jackett feeds, a Usenet indexer, or a tracker definition.',
      fields: [...indexerBase, ...extra, ...indexerTail],
      onValues: (v) => setYaml(v.protocol === 'cardigann' ? String(v.definition_yaml ?? '') : ''),
      beforeSave: (v) => (v.protocol === 'cardigann' && defError ? defError : null),
      drawerActions: (body, id) => <TestButton path="/indexers/test" body={{ ...body, id }} />,
      rowActions: (row, refresh) => <ResetButton row={row} refresh={refresh} />,
      columns: [
        { label: 'Name', render: (r) => <span className="font-medium">{r.name}</span> },
        { label: 'Type', render: (r) => protocolNames[r.protocol] ?? r.protocol },
        { label: 'Priority', render: (r) => r.priority },
        {
          label: 'State',
          className: 'max-w-sm',
          render: (r) =>
            !r.enabled ? (
              <Badge>Off</Badge>
            ) : r.failure_count > 0 ? (
              <div>
                <Badge tone="bad">Failing{r.backoff_until ? ` · retry ${fmtIn(r.backoff_until)}` : ''}</Badge>
                <p className="mt-1 truncate text-xs text-bad" title={r.last_error}>
                  {r.last_error}
                </p>
              </div>
            ) : (
              <Badge tone="good">{r.last_rss_at ? `OK · feed read ${fmtAgo(r.last_rss_at)}` : 'OK'}</Badge>
            ),
        },
      ],
    }
  }, [settings, defError])

  return (
    <div>
      <ResourceManager def={def} />
      {defError && yaml && <div className="mt-3"><ErrorNote>{defError}</ErrorNote></div>}
      <div className="mt-8">
        <ReadyMade />
      </div>
    </div>
  )
}

// --------------------------------------------------------- download clients

type Client = Row & { name: string; kind: string; enabled: boolean; priority: number; protocol: string }

const kindNames: Record<string, string> = { qbittorrent: 'qBittorrent', transmission: 'Transmission', deluge: 'Deluge', rtorrent: 'rTorrent', sabnzbd: 'SABnzbd', nzbget: 'NZBGet', blackhole: 'Watch folder (blackhole)' }
const urlHints: Record<string, string> = {
  qbittorrent: 'The Web UI address, e.g. http://localhost:8080',
  transmission: 'e.g. http://localhost:9091',
  deluge: 'The Web UI address, e.g. http://localhost:8112',
  rtorrent: 'The XML-RPC address, e.g. http://localhost/RPC2',
  sabnzbd: 'e.g. http://localhost:8080',
  nzbget: 'e.g. http://localhost:6789',
}
const kindIs = (...kinds: string[]) => (v: Values) => kinds.includes(String(v.kind))

const clientDef: ResourceDef<Client> = {
  path: '/download-clients',
  queryKey: 'download-clients',
  noun: 'download client',
  emptyTitle: 'No download clients yet',
  empty: 'Marrow hands releases to the download client you already run. Add one for torrents, one for Usenet, or both.',
  fields: [
    { key: 'name', label: 'Name', required: true },
    { key: 'kind', label: 'Type', type: 'select', default: 'qbittorrent', options: Object.entries(kindNames).map(([value, label]) => ({ value, label })) },
    { key: 'url', label: 'Address', type: 'url', config: true, showIf: (v) => v.kind !== 'blackhole', hint: (v) => urlHints[String(v.kind)] },
    { key: 'username', label: 'Username', config: true, showIf: kindIs('qbittorrent', 'transmission', 'rtorrent', 'nzbget') },
    { key: 'password', label: 'Password', type: 'password', config: true, showIf: kindIs('qbittorrent', 'transmission', 'deluge', 'rtorrent', 'nzbget') },
    { key: 'api_key', label: 'API key', type: 'password', config: true, showIf: kindIs('sabnzbd'), hint: 'Under Config > General in SABnzbd.' },
    { key: 'protocol', label: 'Releases', type: 'select', config: true, default: 'torrent', showIf: kindIs('blackhole'), options: [{ value: 'torrent', label: 'Torrents' }, { value: 'usenet', label: 'Usenet (NZB)' }] },
    { key: 'watch_dir', label: 'Watch folder', config: true, showIf: kindIs('blackhole'), hint: 'Marrow drops .torrent, .magnet or .nzb files here.' },
    { key: 'completed_dir', label: 'Completed folder', config: true, showIf: kindIs('blackhole'), hint: 'Where finished downloads appear.' },
    { key: 'enabled', label: 'Enabled', type: 'toggle', default: true },
    { key: 'category', label: 'Category', config: true, default: 'marrow', advanced: true, showIf: (v) => v.kind !== 'blackhole', hint: 'Marrow only touches downloads in this category (label).' },
    { key: 'directory', label: 'Download folder', config: true, advanced: true, showIf: kindIs('qbittorrent', 'transmission', 'deluge', 'rtorrent'), hint: "Blank uses the client's own default." },
    { key: 'priority', label: 'Priority', type: 'number', default: 1, advanced: true, hint: 'With two clients of the same kind, the lower number is used.' },
  ],
  drawerActions: (body, id) => <TestButton path="/download-clients/test" body={{ id, kind: body.kind, config: body.config }} />,
  columns: [
    { label: 'Name', render: (r) => <span className="font-medium">{r.name}</span> },
    { label: 'Type', render: (r) => kindNames[r.kind] ?? r.kind },
    { label: 'Handles', render: (r) => (r.protocol === 'usenet' ? 'Usenet' : 'Torrents') },
    { label: 'State', render: (r) => <Badge tone={r.enabled ? 'good' : 'neutral'}>{r.enabled ? 'On' : 'Off'}</Badge> },
  ],
}

type DownloadConfig = { stall_minutes: number; max_retries: number; usenet_retention_days: number; remove_completed: boolean; search_interval_hours: number; min_seeders: number }

function DownloadRules() {
  const qc = useQueryClient()
  const q = useQuery({ queryKey: ['settings', 'downloads'], queryFn: () => api.get<DownloadConfig>('/settings/downloads') })
  const [v, setV] = useState<DownloadConfig | null>(null)
  useEffect(() => {
    if (q.data) setV(q.data)
  }, [q.data])
  const save = useMutation({
    mutationFn: () => api.put<DownloadConfig>('/settings/downloads', v),
    onSuccess: (d) => (qc.setQueryData(['settings', 'downloads'], d), notify.success('Download rules saved')),
    onError: (e) => notify.error(errorMessage(e)),
  })
  if (!v) return q.error ? <ErrorNote>{errorMessage(q.error)}</ErrorNote> : <Spinner />
  const n = (k: keyof DownloadConfig) => ({ type: 'number', min: 0, value: v[k] as number, onChange: (e: React.ChangeEvent<HTMLInputElement>) => setV({ ...v, [k]: Number(e.target.value) }) })
  return (
    <Panel className="flex max-w-2xl flex-col gap-4 p-5">
      <div className="grid gap-4 sm:grid-cols-2">
        <Field label="Give up on a stalled torrent after (minutes)" hint="No progress and nobody to download from. 0 never gives up.">
          <Input {...n('stall_minutes')} />
        </Field>
        <Field label="Replacement attempts" hint="How many other releases to try after a failure.">
          <Input {...n('max_retries')} />
        </Field>
        <Field label="Search again every (hours)" hint="For titles that are still missing.">
          <Input {...n('search_interval_hours')} />
        </Field>
        <Field label="Minimum seeders">
          <Input {...n('min_seeders')} />
        </Field>
        <Field label="Usenet retention (days)" hint="Older posts are skipped. 0 means no limit.">
          <Input {...n('usenet_retention_days')} />
        </Field>
      </div>
      <Toggle checked={v.remove_completed} onChange={(on) => setV({ ...v, remove_completed: on })} label="Remove downloads from the client once imported" description="Leave off to keep seeding torrents that were hardlinked into the library." />
      <div>
        <Button variant="primary" loading={save.isPending} onClick={() => save.mutate()}>
          Save
        </Button>
      </div>
    </Panel>
  )
}

export function DownloadClients() {
  const clients = useQuery({ queryKey: ['download-clients'], queryFn: () => api.get<Client[]>('/download-clients') })
  const mappings: ResourceDef<Row> = {
    path: '/remote-path-mappings',
    queryKey: 'remote-path-mappings',
    noun: 'path mapping',
    emptyTitle: 'No path mappings',
    empty: 'Only needed when the download client sees its files at a different path from Marrow, as with Docker or another machine.',
    fields: [
      { key: 'download_client_id', label: 'Download client', type: 'select', required: true, options: clients.data?.map((c) => ({ value: c.id, label: c.name })) ?? [], default: clients.data?.[0]?.id ?? '' },
      { key: 'client_path', label: 'Path as the client sees it', required: true, placeholder: '/downloads' },
      { key: 'local_path', label: 'The same folder as Marrow sees it', required: true, placeholder: '/mnt/storage/downloads' },
    ],
    beforeSave: (v) => ((v.download_client_id = Number(v.download_client_id)) ? null : 'Pick a download client'),
    columns: [
      { label: 'Client', render: (r) => clients.data?.find((c) => c.id === r.download_client_id)?.name ?? '' },
      { label: 'Client path', render: (r) => <span className="font-mono text-xs">{String(r.client_path)}</span> },
      { label: 'Marrow path', render: (r) => <span className="font-mono text-xs">{String(r.local_path)}</span> },
    ],
  }
  return (
    <div>
      <Section title="Clients">
        <ResourceManager def={clientDef} />
      </Section>
      {!!clients.data?.length && (
        <Section title="Remote path mappings">
          <ResourceManager def={mappings} />
        </Section>
      )}
      <Section title="Rules" description="What happens when a download goes wrong.">
        <DownloadRules />
      </Section>
    </div>
  )
}

// ---------------------------------------------------------------- subtitles

type ProviderInfo = { name: string; label: string; fields: { key: string; label: string; secret: boolean; hint?: string }[] }
type SubConfig = { enabled: boolean; languages: string[]; hearing_impaired: boolean; min_score: number; providers: Record<string, Record<string, string>>; available: ProviderInfo[] }

export function SubtitleSettings() {
  const qc = useQueryClient()
  const q = useQuery({ queryKey: ['settings', 'subtitles'], queryFn: () => api.get<SubConfig>('/settings/subtitles') })
  const [v, setV] = useState<SubConfig | null>(null)
  useEffect(() => {
    if (q.data) setV(q.data)
  }, [q.data])
  const save = useMutation({
    mutationFn: () => api.put<SubConfig>('/settings/subtitles', v),
    onSuccess: (d) => (qc.setQueryData(['settings', 'subtitles'], d), notify.success('Subtitle settings saved')),
    onError: (e) => notify.error(errorMessage(e)),
  })
  const test = useMutation({
    mutationFn: (name: string) => api.post(`/settings/subtitles/test/${name}`, v?.providers[name] ?? {}),
    onSuccess: () => notify.success('It works'),
    onError: (e) => notify.error('That did not work', errorMessage(e)),
  })
  if (!v) return q.error ? <ErrorNote>{errorMessage(q.error)}</ErrorNote> : <Spinner />
  const unused = languages.filter(([c]) => !v.languages.includes(c))
  return (
    <div className="max-w-2xl">
      <Section title="Subtitles" description="Embedded subtitles are always available in the player. This adds downloads for the languages a file lacks.">
        <Panel className="flex flex-col gap-4 p-5">
          <Toggle checked={v.enabled} onChange={(on) => setV({ ...v, enabled: on })} label="Download missing subtitles after import" />
          <Field label="Languages" hint="In order of preference.">
            <div className="flex flex-wrap items-center gap-2">
              {v.languages.map((l) => (
                <span key={l} className="inline-flex h-8 items-center gap-1 rounded-full bg-ink/8 pr-1 pl-3 text-[13px]">
                  {languageName(l)}
                  <button type="button" aria-label={`Remove ${languageName(l)}`} className="grid size-6 place-items-center rounded-full hover:bg-ink/10" onClick={() => setV({ ...v, languages: v.languages.filter((x) => x !== l) })}>
                    <X className="size-3.5" />
                  </button>
                </span>
              ))}
              {unused.length > 0 && (
                <Select aria-label="Add a language" className="h-8 w-auto text-[13px]" value="" onChange={(e) => e.target.value && setV({ ...v, languages: [...v.languages, e.target.value] })}>
                  <option value="">Add a language...</option>
                  {unused.map(([c, n]) => (
                    <option key={c} value={c}>
                      {n}
                    </option>
                  ))}
                </Select>
              )}
            </div>
          </Field>
          <Toggle checked={v.hearing_impaired} onChange={(on) => setV({ ...v, hearing_impaired: on })} label="Prefer subtitles for the deaf and hard of hearing" />
          <Field label={`Minimum match: ${v.min_score}`} hint="Higher means fewer but better-timed subtitles. 60 needs the same source or release group; 85 needs an exact file match.">
            <Slider label="Minimum match score" value={v.min_score} min={40} max={95} step={5} onChange={(n) => setV({ ...v, min_score: n })} />
          </Field>
        </Panel>
      </Section>
      <Section title="Providers">
        {v.available.map((p) => {
          const on = p.name in v.providers
          const set = v.providers[p.name] ?? {}
          return (
            <Panel key={p.name} className="mb-3 flex flex-col gap-4 p-5">
              <Toggle
                checked={on}
                label={p.label}
                onChange={(next) => {
                  const providers = { ...v.providers }
                  if (next) providers[p.name] = {}
                  else delete providers[p.name]
                  setV({ ...v, providers })
                }}
              />
              {on && (
                <>
                  <div className="grid gap-4 sm:grid-cols-2">
                    {p.fields.map((f) => (
                      <Field key={f.key} label={f.label} hint={f.hint}>
                        <Input type={f.secret ? 'password' : 'text'} autoComplete={f.secret ? 'new-password' : 'off'} value={set[f.key] ?? ''} onChange={(e) => setV({ ...v, providers: { ...v.providers, [p.name]: { ...set, [f.key]: e.target.value } } })} />
                      </Field>
                    ))}
                  </div>
                  <div>
                    <Button variant="glass" size="sm" icon={<PlugZap />} loading={test.isPending} onClick={() => test.mutate(p.name)}>
                      Test
                    </Button>
                  </div>
                </>
              )}
            </Panel>
          )
        })}
        {v.enabled && Object.keys(v.providers).length === 0 && <Note tone="warn">Turn on a provider, or nothing will be downloaded.</Note>}
      </Section>
      <Button variant="primary" loading={save.isPending} onClick={() => save.mutate()}>
        Save
      </Button>
    </div>
  )
}
