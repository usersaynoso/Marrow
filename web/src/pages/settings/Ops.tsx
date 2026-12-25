// Operations settings: notifications, backups, remote access, health checks
// and bringing an existing library across.

import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { CheckCircle2, CircleAlert, Download, Info, Pencil, Plus, RefreshCw, Send, Trash2, XCircle } from 'lucide-react'
import { useEffect, useState, type ReactNode } from 'react'
import { Link } from 'react-router'

import { api, errorMessage } from '@/lib/api'
import { fmtAgo, fmtBytes, fmtDateTime } from '@/lib/format'
import type { RootFolder } from '@/lib/types'
import { Badge, Button, Checkbox, Empty, ErrorNote, Field, IconButton, Input, Note, Panel, Section, Select, Spinner, Tabs, Toggle } from '@/ui/kit'
import { useLibraryOptions } from '@/ui/media'
import { Advanced, Drawer, Modal } from '@/ui/overlay'
import { notify } from '@/ui/toast'

// ------------------------------------------------------------ notifications

type Channel = { id: number; name: string; kind: string; enabled: boolean; events_json: string[] | null; config: Record<string, string> }
type NotifyMeta = { kinds: string[]; events: { id: string; label: string }[]; default_events: string[] }
type KindField = { key: string; label: string; secret?: boolean; placeholder?: string; hint?: string; optional?: boolean }

const kindNames: Record<string, string> = { discord: 'Discord', telegram: 'Telegram', slack: 'Slack', pushover: 'Pushover', ntfy: 'ntfy', gotify: 'Gotify', webhook: 'Webhook' }
const kindFields: Record<string, KindField[]> = {
  discord: [{ key: 'webhook_url', label: 'Webhook address', secret: true, hint: 'In Discord: channel settings, Integrations, Webhooks, New Webhook, Copy Webhook URL.' }],
  slack: [{ key: 'webhook_url', label: 'Webhook address', secret: true, hint: 'Create an incoming webhook for the channel in your Slack workspace settings.' }],
  telegram: [
    { key: 'bot_token', label: 'Bot token', secret: true, hint: 'Message @BotFather, send /newbot, and copy the token it gives you.' },
    { key: 'chat_id', label: 'Chat ID', hint: 'The chat or group the bot should post in. Message @userinfobot to find yours.' },
  ],
  pushover: [
    { key: 'app_token', label: 'Application token', secret: true, hint: 'Create an application at pushover.net and copy its API token.' },
    { key: 'user_key', label: 'User key', secret: true, hint: 'Shown on your Pushover dashboard.' },
  ],
  ntfy: [
    { key: 'topic', label: 'Topic' },
    { key: 'url', label: 'Server address', placeholder: 'https://ntfy.sh', optional: true, hint: 'Leave empty to use ntfy.sh.' },
    { key: 'token', label: 'Access token', secret: true, optional: true },
  ],
  gotify: [
    { key: 'url', label: 'Server address', placeholder: 'https://gotify.example.com' },
    { key: 'app_token', label: 'Application token', secret: true },
  ],
  webhook: [
    { key: 'url', label: 'Address', placeholder: 'https://example.com/hook', hint: 'Marrow sends a JSON POST for each event.' },
    { key: 'secret', label: 'Signing secret', secret: true, optional: true, hint: 'If set, each request carries an X-Marrow-Signature header (HMAC SHA-256 of the body).' },
  ],
}

function ChannelDrawer({ meta, row, onClose }: { meta: NotifyMeta; row: Channel | 'new'; onClose: () => void }) {
  const qc = useQueryClient()
  const editing = row !== 'new' ? row : null
  const [name, setName] = useState(editing?.name ?? '')
  const [kind, setKind] = useState(editing?.kind ?? 'discord')
  const [enabled, setEnabled] = useState(editing?.enabled ?? true)
  const [events, setEvents] = useState<string[]>(editing?.events_json ?? meta.default_events)
  const [config, setConfig] = useState<Record<string, string>>(editing?.config ?? {})
  const body = () => ({ name: name.trim() || kindNames[kind], kind, enabled, events_json: events, config })
  const save = useMutation({
    mutationFn: () => (editing ? api.put(`/notification-channels/${editing.id}`, body()) : api.post('/notification-channels', body())),
    onSuccess: () => (void qc.invalidateQueries({ queryKey: ['notification-channels'] }), notify.success('Saved'), onClose()),
    onError: (e) => notify.error(errorMessage(e)),
  })
  const test = useMutation({
    mutationFn: () => api.post<{ message: string }>('/notification-channels/test', { id: editing?.id ?? 0, kind, config }),
    onSuccess: (d) => notify.success(d.message),
    onError: (e) => notify.error('The test message failed', errorMessage(e)),
  })
  return (
    <Drawer
      open
      onClose={onClose}
      title={editing ? `Edit ${editing.name}` : 'Add a notification'}
      footer={
        <>
          <Button icon={<Send />} loading={test.isPending} onClick={() => test.mutate()}>
            Send a test
          </Button>
          <Button variant="primary" loading={save.isPending} onClick={() => save.mutate()}>
            Save
          </Button>
        </>
      }
    >
      <div className="flex flex-col gap-4">
        {!editing && (
          <Field label="Service">
            <Select value={kind} onChange={(e) => (setKind(e.target.value), setConfig({}))}>
              {meta.kinds.map((k) => (
                <option key={k} value={k}>
                  {kindNames[k] ?? k}
                </option>
              ))}
            </Select>
          </Field>
        )}
        <Field label="Name">
          <Input value={name} placeholder={kindNames[kind]} onChange={(e) => setName(e.target.value)} />
        </Field>
        {(kindFields[kind] ?? []).map((f) => (
          <Field key={f.key} label={f.optional ? `${f.label} (optional)` : f.label} hint={f.hint}>
            <Input type={f.secret ? 'password' : 'text'} autoComplete="off" value={config[f.key] ?? ''} placeholder={f.placeholder} onChange={(e) => setConfig({ ...config, [f.key]: e.target.value })} />
          </Field>
        ))}
        <div>
          <p className="mb-2 text-[13px] font-semibold">Tell me when</p>
          <div className="flex flex-col gap-2">
            {meta.events.map((ev) => (
              <Checkbox key={ev.id} label={ev.label} checked={events.includes(ev.id)} onChange={(on) => setEvents(on ? [...events, ev.id] : events.filter((x) => x !== ev.id))} />
            ))}
          </div>
        </div>
        <Toggle label="Enabled" checked={enabled} onChange={setEnabled} />
      </div>
    </Drawer>
  )
}

export function Notifications() {
  const qc = useQueryClient()
  const q = useQuery({ queryKey: ['notification-channels'], queryFn: () => api.get<Channel[]>('/notification-channels') })
  const meta = useQuery({ queryKey: ['notifications-meta'], queryFn: () => api.get<NotifyMeta>('/notifications/meta'), staleTime: Infinity })
  const [open, setOpen] = useState<Channel | 'new' | null>(null)
  const [gone, setGone] = useState<Channel | null>(null)
  const del = useMutation({
    mutationFn: (id: number) => api.del(`/notification-channels/${id}`),
    onSuccess: () => (void qc.invalidateQueries({ queryKey: ['notification-channels'] }), setGone(null)),
    onError: (e) => notify.error(errorMessage(e)),
  })
  if (!q.data || !meta.data) return q.error || meta.error ? <ErrorNote>{errorMessage(q.error ?? meta.error)}</ErrorNote> : <Spinner />
  const label = (id: string) => meta.data.events.find((e) => e.id === id)?.label ?? id
  return (
    <Section
      title="Notifications"
      description="Messages sent to your phone or chat when something happens. Everything also shows in the browser while Marrow is open."
      actions={
        <Button variant="primary" icon={<Plus />} onClick={() => setOpen('new')}>
          Add a notification
        </Button>
      }
    >
      {q.data.length === 0 ? (
        <Panel>
          <Empty title="No notifications yet">Add Discord, Telegram, Slack, Pushover, ntfy, Gotify or a plain webhook.</Empty>
        </Panel>
      ) : (
        <Panel className="divide-y divide-line">
          {q.data.map((c) => (
            <div key={c.id} className="flex items-center gap-3 px-4 py-3">
              <div className="min-w-0 flex-1">
                <p className="flex items-center gap-2 text-sm font-semibold">
                  {c.name}
                  <Badge>{kindNames[c.kind] ?? c.kind}</Badge>
                  {!c.enabled && <Badge tone="warn">Off</Badge>}
                </p>
                <p className="mt-0.5 truncate text-[13px] text-muted">{(c.events_json ?? []).map(label).join(' · ') || 'No events chosen'}</p>
              </div>
              <IconButton label={`Edit ${c.name}`} onClick={() => setOpen(c)}>
                <Pencil />
              </IconButton>
              <IconButton label={`Delete ${c.name}`} onClick={() => setGone(c)}>
                <Trash2 />
              </IconButton>
            </div>
          ))}
        </Panel>
      )}
      {open && <ChannelDrawer key={open === 'new' ? 'new' : open.id} meta={meta.data} row={open} onClose={() => setOpen(null)} />}
      <Modal
        open={!!gone}
        onClose={() => setGone(null)}
        title={`Delete ${gone?.name}?`}
        footer={
          <>
            <Button onClick={() => setGone(null)}>Cancel</Button>
            <Button variant="danger" loading={del.isPending} onClick={() => gone && del.mutate(gone.id)}>
              Delete
            </Button>
          </>
        }
      >
        <p className="text-sm text-muted">Marrow will stop sending messages there.</p>
      </Modal>
    </Section>
  )
}

// ------------------------------------------------------------------ backups

type BackupEntry = { id: number; name: string; kind: string; size_bytes: number; schema_version: number; created_at: number; missing: boolean }
type BackupConfig = { enabled: boolean; interval_hours: number; keep: number; include_key: boolean }
type BackupState = { entries: BackupEntry[]; config: BackupConfig; key_source: string; can_include_key: boolean; folder: string }

export function Backups() {
  const qc = useQueryClient()
  const q = useQuery({ queryKey: ['backups'], queryFn: () => api.get<BackupState>('/backups') })
  const [cfg, setCfg] = useState<BackupConfig | null>(null)
  const [gone, setGone] = useState<BackupEntry | null>(null)
  useEffect(() => {
    if (q.data) setCfg(q.data.config)
  }, [q.data])
  const put = (d: BackupState) => qc.setQueryData(['backups'], d)
  const create = useMutation({ mutationFn: () => api.post<BackupState>('/backups'), onSuccess: (d) => (put(d), notify.success('Backup made')), onError: (e) => notify.error(errorMessage(e)) })
  const save = useMutation({ mutationFn: () => api.put<BackupState>('/settings/backups', cfg), onSuccess: (d) => (put(d), notify.success('Saved')), onError: (e) => notify.error(errorMessage(e)) })
  const del = useMutation({
    mutationFn: (id: number) => api.del(`/backups/${id}`),
    onSuccess: () => (void qc.invalidateQueries({ queryKey: ['backups'] }), setGone(null)),
    onError: (e) => notify.error(errorMessage(e)),
  })
  if (!q.data || !cfg) return q.error ? <ErrorNote>{errorMessage(q.error)}</ErrorNote> : <Spinner />
  const d = q.data
  return (
    <div className="max-w-3xl">
      <Section title="Schedule" description="A backup holds the database: your library, settings, users and history. It does not hold the media files themselves.">
        <Panel className="flex flex-col gap-4 p-5">
          <Toggle label="Back up on a schedule" checked={cfg.enabled} onChange={(on) => setCfg({ ...cfg, enabled: on })} />
          <div className="grid gap-4 sm:grid-cols-2">
            <Field label="Every (hours)">
              <Input type="number" min={1} max={720} value={cfg.interval_hours} disabled={!cfg.enabled} onChange={(e) => setCfg({ ...cfg, interval_hours: Number(e.target.value) })} />
            </Field>
            <Field label="Scheduled backups to keep" hint="Older ones are deleted. Backups you make by hand are never deleted for you.">
              <Input type="number" min={1} max={365} value={cfg.keep} onChange={(e) => setCfg({ ...cfg, keep: Number(e.target.value) })} />
            </Field>
          </div>
          {d.can_include_key ? (
            <Toggle
              label="Include the encryption key"
              description="Saved passwords and API keys are encrypted with this key. With it, a backup restores on any machine; anyone holding the file can also read those secrets."
              checked={cfg.include_key}
              onChange={(on) => setCfg({ ...cfg, include_key: on })}
            />
          ) : (
            <Note>The encryption key comes from {d.key_source === 'env' ? 'an environment variable' : d.key_source === 'file' ? 'a key file of your own' : 'the system keyring'}, so it is never part of a backup. Keep a copy of it somewhere safe: saved passwords cannot be read without it.</Note>
          )}
          {!cfg.include_key && d.can_include_key && <Note tone="warn">Without the key, a backup restored on another machine keeps your library but loses saved passwords and API keys. Keep a copy of master.key from the data folder.</Note>}
          <div>
            <Button variant="primary" loading={save.isPending} onClick={() => save.mutate()}>
              Save
            </Button>
          </div>
        </Panel>
      </Section>
      <Section
        title="Backups"
        description={`Kept in ${d.folder}.`}
        actions={
          <Button icon={<Plus />} loading={create.isPending} onClick={() => create.mutate()}>
            Back up now
          </Button>
        }
      >
        {d.entries.length === 0 ? (
          <Panel>
            <Empty title="No backups yet">The first scheduled backup runs within the hour, or make one now.</Empty>
          </Panel>
        ) : (
          <Panel className="divide-y divide-line">
            {d.entries.map((b) => (
              <div key={b.id} className="flex items-center gap-3 px-4 py-3">
                <div className="min-w-0 flex-1">
                  <p className="truncate text-sm font-semibold">{fmtDateTime(b.created_at)}</p>
                  <p className="mt-0.5 truncate text-[13px] text-muted">
                    {b.kind === 'manual' ? 'Made by hand' : b.kind === 'pre-migration' ? 'Before an update' : 'Scheduled'} · {fmtBytes(b.size_bytes)} · {b.name}
                  </p>
                </div>
                {b.missing ? (
                  <Badge tone="bad">File missing</Badge>
                ) : (
                  <a href={`/api/v1/backups/${b.id}/download`} download={b.name} aria-label={`Download ${b.name}`} className="inline-flex size-9 items-center justify-center rounded-full text-muted hover:text-ink">
                    <Download className="size-4.5" />
                  </a>
                )}
                <IconButton label={`Delete ${b.name}`} onClick={() => setGone(b)}>
                  <Trash2 />
                </IconButton>
              </div>
            ))}
          </Panel>
        )}
      </Section>
      <Section title="Restoring" description="Restoring replaces the whole database, so it is done with Marrow stopped.">
        <Panel className="p-5 text-[13px] text-muted">
          <ol className="list-decimal space-y-1.5 pl-5">
            <li>Stop Marrow.</li>
            <li>
              Run <code className="rounded bg-ink/8 px-1.5 py-0.5 font-mono text-ink">marrowctl backup restore FILE</code> with the backup you want.
            </li>
            <li>Start Marrow again. The database it replaced is kept beside the new one in case you change your mind.</li>
          </ol>
          <p className="mt-3">
            Marrow makes a <strong>Before an update</strong> copy by itself whenever a new version changes the database, and keeps the newest three. To go back to an older version of Marrow, restore the copy made before the update, then install the older version before starting it.
          </p>
        </Panel>
      </Section>
      <Modal
        open={!!gone}
        onClose={() => setGone(null)}
        title="Delete this backup?"
        footer={
          <>
            <Button onClick={() => setGone(null)}>Cancel</Button>
            <Button variant="danger" loading={del.isPending} onClick={() => gone && del.mutate(gone.id)}>
              Delete
            </Button>
          </>
        }
      >
        <p className="text-sm text-muted">{gone?.name} will be deleted from disk. This cannot be undone.</p>
      </Modal>
    </div>
  )
}

// ------------------------------------------------------------ remote access

type TunnelConfig = { mode: string; token?: string; has_token: boolean; binary_path: string; hostname: string }
type TunnelStatus = { mode: string; state: string; url: string; connections: number; error: string; since: number; binary: string; version: string; restarts: number }
type TunnelState = { config: TunnelConfig; status: TunnelStatus; binary: { path?: string; version?: string; error?: string }; in_container: boolean; lan_trust: boolean }

const stateBadge: Record<string, { tone: 'good' | 'warn' | 'bad' | 'neutral' | 'accent'; label: string }> = {
  off: { tone: 'neutral', label: 'Off' },
  starting: { tone: 'accent', label: 'Connecting' },
  connected: { tone: 'good', label: 'Connected' },
  down: { tone: 'warn', label: 'Down, retrying' },
  error: { tone: 'bad', label: 'Failed' },
}

export function RemoteAccess() {
  const qc = useQueryClient()
  const q = useQuery({ queryKey: ['tunnel'], queryFn: () => api.get<TunnelState>('/tunnel'), refetchInterval: (query) => (['starting', 'down'].includes(query.state.data?.status.state ?? '') ? 2000 : false) })
  const [mode, setMode] = useState('off')
  const [token, setToken] = useState('')
  const [hostname, setHostname] = useState('')
  const [binary, setBinary] = useState('')
  const [loaded, setLoaded] = useState(false)
  useEffect(() => {
    if (q.data && !loaded) {
      setMode(q.data.config.mode || 'off')
      setHostname(q.data.config.hostname)
      setBinary(q.data.config.binary_path)
      setLoaded(true)
    }
  }, [q.data, loaded])
  const save = useMutation({
    mutationFn: () => api.put<TunnelState>('/tunnel', { mode, token, hostname: hostname.trim(), binary_path: binary.trim() }),
    onSuccess: (d) => (qc.setQueryData(['tunnel'], d), setToken(''), notify.success(mode === 'off' ? 'Remote access is off' : 'Saved')),
    onError: (e) => notify.error(errorMessage(e)),
  })
  const forget = useMutation({
    mutationFn: () => api.del<TunnelState>('/tunnel/token'),
    onSuccess: (d) => (qc.setQueryData(['tunnel'], d), setMode('off'), notify.success('The token was forgotten')),
    onError: (e) => notify.error(errorMessage(e)),
  })
  if (!q.data) return q.error ? <ErrorNote>{errorMessage(q.error)}</ErrorNote> : <Spinner />
  const d = q.data
  const st = stateBadge[d.status.state] ?? stateBadge.off
  const needsBinary = mode === 'token' || mode === 'quick'
  return (
    <div className="max-w-2xl">
      <Section title="Remote access" description="Reach Marrow from outside your home through a Cloudflare Tunnel. Nothing needs opening on your router.">
        <Panel className="flex flex-col gap-4 p-5">
          <div className="flex flex-wrap items-center gap-2.5">
            <Badge tone={st.tone}>{st.label}</Badge>
            {d.status.url && (
              <a href={d.status.url} target="_blank" rel="noreferrer" className="text-sm font-medium text-accent hover:underline">
                {d.status.url}
              </a>
            )}
            {d.status.state === 'connected' && d.status.connections > 0 && <span className="text-[13px] text-muted">{d.status.connections} connections to Cloudflare</span>}
          </div>
          {d.status.error && <ErrorNote>{d.status.error}</ErrorNote>}
          {d.lan_trust && mode !== 'off' && (
            <Note tone="warn">
              Home network trust is on. Visitors through the tunnel are never treated as being at home and must sign in, but check every account has a strong password first.
            </Note>
          )}
          <Tabs
            label="How to connect"
            value={mode}
            onChange={setMode}
            options={[
              { value: 'off', label: 'Off' },
              { value: 'token', label: 'My domain' },
              { value: 'quick', label: 'Quick link' },
              { value: 'external', label: 'Already set up' },
            ]}
          />
          {mode === 'token' && (
            <>
              <p className="text-[13px] text-muted">
                In the Cloudflare dashboard open Zero Trust, Networks, Tunnels and create a tunnel. Give it a public hostname pointing at this server, then paste the tunnel token here.
              </p>
              <Field label="Tunnel token" hint={d.config.has_token ? 'A token is saved. Leave this empty to keep it.' : undefined}>
                <Input type="password" autoComplete="off" value={token} placeholder={d.config.has_token ? '••••••••' : ''} onChange={(e) => setToken(e.target.value)} />
              </Field>
              <Field label="Public address (optional)" hint="The hostname you gave the tunnel, so Marrow can show and check it.">
                <Input value={hostname} placeholder="marrow.example.com" onChange={(e) => setHostname(e.target.value)} />
              </Field>
            </>
          )}
          {mode === 'quick' && <Note>A quick link needs no Cloudflare account. The address is random, changes every time Marrow restarts, and comes with no uptime promise. Good for trying things out.</Note>}
          {mode === 'external' && (
            <>
              <p className="text-[13px] text-muted">Use this when cloudflared, or another reverse proxy, already runs elsewhere and points at Marrow. Marrow only checks that the address answers.</p>
              <Field label="Public address">
                <Input value={hostname} placeholder="marrow.example.com" onChange={(e) => setHostname(e.target.value)} />
              </Field>
            </>
          )}
          {needsBinary &&
            (d.binary.error ? (
              <Note tone="warn">
                {d.binary.error} {d.in_container ? 'The official Marrow image includes it.' : 'Install cloudflared from Cloudflare, or give its path below.'}
              </Note>
            ) : (
              <p className="text-[13px] text-muted">
                Using cloudflared {d.binary.version} at {d.binary.path}.
              </p>
            ))}
          {needsBinary && (
            <Advanced>
              <Field label="Path to cloudflared" hint="Leave empty to find it automatically.">
                <Input value={binary} placeholder="/usr/local/bin/cloudflared" onChange={(e) => setBinary(e.target.value)} />
              </Field>
            </Advanced>
          )}
          <div className="flex flex-wrap gap-2.5">
            <Button variant="primary" loading={save.isPending} onClick={() => save.mutate()}>
              Save
            </Button>
            {d.config.has_token && (
              <Button variant="quiet" loading={forget.isPending} onClick={() => forget.mutate()}>
                Forget the saved token
              </Button>
            )}
          </div>
        </Panel>
      </Section>
    </div>
  )
}

// ------------------------------------------------------------------- health

type DoctorResult = { id: string; group: string; title: string; status: 'ok' | 'info' | 'warn' | 'fail'; message: string; fix?: string; link?: string; ms: number }
type DoctorReport = { at: number; worst: string; counts: { ok: number; info: number; warn: number; fail: number }; results: DoctorResult[] }

const statusIcon: Record<string, ReactNode> = {
  ok: <CheckCircle2 className="size-4.5 text-good" />,
  info: <Info className="size-4.5 text-muted" />,
  warn: <CircleAlert className="size-4.5 text-warn" />,
  fail: <XCircle className="size-4.5 text-bad" />,
}

export function Health() {
  const q = useQuery({ queryKey: ['doctor'], queryFn: () => api.get<DoctorReport>('/doctor'), staleTime: 60_000, refetchOnWindowFocus: false })
  if (!q.data) return q.error ? <ErrorNote>{errorMessage(q.error)}</ErrorNote> : <Spinner />
  const groups: [string, DoctorResult[]][] = []
  for (const r of q.data.results) {
    const g = groups.find(([name]) => name === r.group)
    if (g) g[1].push(r)
    else groups.push([r.group, [r]])
  }
  const c = q.data.counts
  return (
    <div className="max-w-3xl">
      <Section
        title="Health"
        description={`${c.fail > 0 ? `${c.fail} failing` : 'Nothing failing'}, ${c.warn} to look at, ${c.ok} fine. Checked ${fmtAgo(q.data.at)}.`}
        actions={
          <div className="flex gap-2.5">
            <Button icon={<Download />} onClick={() => void (window.location.href = '/api/v1/doctor/bundle')}>
              Support bundle
            </Button>
            <Button variant="primary" icon={<RefreshCw />} loading={q.isFetching} onClick={() => void q.refetch()}>
              Check again
            </Button>
          </div>
        }
      >
        <div className="flex flex-col gap-4">
          {groups.map(([name, rows]) => (
            <Panel key={name}>
              <p className="border-b border-line px-4 py-2.5 text-[12px] font-semibold tracking-wide text-muted uppercase">{name}</p>
              <div className="divide-y divide-line">
                {rows.map((r) => (
                  <div key={r.id} className="flex gap-3 px-4 py-3">
                    <div className="mt-0.5 shrink-0">{statusIcon[r.status]}</div>
                    <div className="min-w-0 flex-1">
                      <p className="text-sm font-semibold">{r.title}</p>
                      <p className="mt-0.5 text-[13px] break-words text-muted">{r.message}</p>
                      {r.fix && (
                        <p className="mt-1 text-[13px]">
                          {r.fix}{' '}
                          {r.link && (
                            <Link to={r.link} className="font-medium text-accent hover:underline">
                              Open
                            </Link>
                          )}
                        </p>
                      )}
                    </div>
                  </div>
                ))}
              </div>
            </Panel>
          ))}
        </div>
        <p className="mt-4 text-[13px] text-muted">The support bundle is a zip of these results, recent logs and settings, with passwords, keys and tokens removed. Read it before sharing it.</p>
      </Section>
    </div>
  )
}

// ------------------------------------------------------------------- import

type ImportStatus = { running: boolean; label: string; total: number; done: number; added: number; existing: number; files: number; problems: string[]; started_at: number; finished_at: number }

function ImportProgress() {
  const qc = useQueryClient()
  const q = useQuery({ queryKey: ['import-status'], queryFn: () => api.get<ImportStatus>('/import/status'), refetchInterval: (query) => (query.state.data?.running ? 1000 : false) })
  const st = q.data
  const running = st?.running
  useEffect(() => {
    if (st && !st.running && st.finished_at) void qc.invalidateQueries({ queryKey: ['library'] })
  }, [st?.running, st?.finished_at]) // eslint-disable-line react-hooks/exhaustive-deps
  if (!st || (!st.running && !st.finished_at)) return null
  const pct = st.total > 0 ? Math.round((st.done / st.total) * 100) : 0
  return (
    <Section title={running ? st.label : 'Last import'} description={running ? `${st.done} of ${st.total} titles` : `Finished ${fmtAgo(st.finished_at)}`}>
      <Panel className="flex flex-col gap-3 p-5">
        {running && (
          <div className="h-2 overflow-hidden rounded-full bg-ink/8" role="progressbar" aria-valuenow={pct} aria-valuemin={0} aria-valuemax={100}>
            <div className="h-full rounded-full bg-accent transition-[width]" style={{ width: `${pct}%` }} />
          </div>
        )}
        <p className="text-sm">
          {st.added} added · {st.existing} already here · {st.files} files taken on
        </p>
        {st.problems.length > 0 && (
          <details>
            <summary className="cursor-pointer text-[13px] font-semibold text-warn">{st.problems.length} need a look</summary>
            <ul className="mt-2 max-h-64 space-y-1 overflow-y-auto text-[13px] text-muted">
              {st.problems.map((p, i) => (
                <li key={i} className="break-words">
                  {p}
                </li>
              ))}
            </ul>
          </details>
        )}
      </Panel>
    </Section>
  )
}

type ArrTitle = { media_type: string; title: string; year: number; monitored: boolean; has_files: boolean; in_library: boolean; files_reachable: boolean; path: string; local_path: string; profile: string }
type ArrPreview = { app: { app: string; version: string }; titles: ArrTitle[]; monitored: number; in_library: number; files_reachable: number }

function ArrImport() {
  const qc = useQueryClient()
  const opts = useLibraryOptions()
  const [kind, setKind] = useState('radarr')
  const [url, setUrl] = useState('')
  const [key, setKey] = useState('')
  const [preset, setPreset] = useState('')
  const [monitoredOnly, setMonitoredOnly] = useState(false)
  const [takeFiles, setTakeFiles] = useState(true)
  const [from, setFrom] = useState('')
  const [to, setTo] = useState('')
  const [preview, setPreview] = useState<ArrPreview | null>(null)
  const body = () => ({ kind, url: url.trim(), api_key: key.trim(), preset_id: preset ? Number(preset) : null, monitored_only: monitoredOnly, take_files: takeFiles, path_from: from.trim(), path_to: to.trim() })
  const look = useMutation({ mutationFn: () => api.post<ArrPreview>('/import/arr/preview', body()), onSuccess: setPreview, onError: (e) => (setPreview(null), notify.error(errorMessage(e))) })
  const run = useMutation({
    mutationFn: () => api.post('/import/arr/run', body()),
    onSuccess: () => (void qc.invalidateQueries({ queryKey: ['import-status'] }), setPreview(null), notify.info('Import started')),
    onError: (e) => notify.error(errorMessage(e)),
  })
  const name = kind === 'radarr' ? 'Radarr' : 'Sonarr'
  const withFiles = preview?.titles.filter((t) => t.has_files).length ?? 0
  const sample = preview?.titles.find((t) => t.has_files && !t.files_reachable)
  return (
    <Section title="From Radarr or Sonarr" description="Brings across every title, whether it is monitored, and the files it already has. Nothing is changed in Radarr or Sonarr, and no file is moved.">
      <Panel className="flex flex-col gap-4 p-5">
        <Tabs
          label="App"
          value={kind}
          onChange={(v) => (setKind(v), setPreview(null))}
          options={[
            { value: 'radarr', label: 'Radarr (films)' },
            { value: 'sonarr', label: 'Sonarr (series)' },
          ]}
        />
        <div className="grid gap-4 sm:grid-cols-2">
          <Field label={`${name} address`}>
            <Input value={url} placeholder={kind === 'radarr' ? 'http://localhost:7878' : 'http://localhost:8989'} onChange={(e) => setUrl(e.target.value)} />
          </Field>
          <Field label="API key" hint={`In ${name}: Settings, General.`}>
            <Input type="password" autoComplete="off" value={key} onChange={(e) => setKey(e.target.value)} />
          </Field>
        </div>
        <Field label="Quality preset for these titles">
          <Select value={preset} onChange={(e) => setPreset(e.target.value)}>
            <option value="">The default preset</option>
            {(opts.data?.presets ?? []).map((p) => (
              <option key={p.id} value={p.id}>
                {p.name}
              </option>
            ))}
          </Select>
        </Field>
        <Toggle label="Only monitored titles" checked={monitoredOnly} onChange={setMonitoredOnly} />
        <Toggle label="Take on the files they already have" description="The files stay exactly where they are. Their folder must be inside one of your library folders." checked={takeFiles} onChange={setTakeFiles} />
        {takeFiles && (
          <Advanced label="Paths look different in the other app" defaultOpen={!!from}>
            <p className="text-[13px] text-muted">If {name} runs in a container it may see your library at another path. Say what its path is, and where the same folder is for Marrow.</p>
            <div className="grid gap-4 sm:grid-cols-2">
              <Field label={`Path in ${name}`}>
                <Input value={from} placeholder={kind === 'radarr' ? '/movies' : '/tv'} onChange={(e) => setFrom(e.target.value)} />
              </Field>
              <Field label="Same folder in Marrow">
                <Input value={to} placeholder="/mnt/media/Films" onChange={(e) => setTo(e.target.value)} />
              </Field>
            </div>
          </Advanced>
        )}
        <div>
          <Button loading={look.isPending} disabled={!url.trim() || !key.trim()} onClick={() => look.mutate()}>
            Look first
          </Button>
        </div>
        {preview && (
          <div className="flex flex-col gap-3 border-t border-line pt-4">
            <p className="text-sm">
              {preview.app.app} {preview.app.version}: <strong>{preview.titles.length}</strong> titles, {preview.monitored} monitored, {preview.in_library} already in Marrow.
              {takeFiles && ` ${preview.files_reachable} of ${withFiles} with files can be taken on.`}
            </p>
            {takeFiles && sample && (
              <Note tone="warn">
                Some files cannot be found from here, for example {sample.local_path}. Either that folder is not inside a library folder (add it under Storage and folders), or the paths need mapping above. Those titles will still be added, without their files.
              </Note>
            )}
            <div className="max-h-72 overflow-y-auto rounded-xl border border-line">
              <table className="w-full text-left text-[13px]">
                <tbody className="divide-y divide-line">
                  {preview.titles.slice(0, 500).map((t, i) => (
                    <tr key={i}>
                      <td className="px-3 py-1.5">
                        {t.title} <span className="text-muted">{t.year || ''}</span>
                      </td>
                      <td className="px-3 py-1.5 text-right whitespace-nowrap">
                        {t.in_library ? <Badge>Already here</Badge> : !t.monitored ? <Badge>Not monitored</Badge> : null} {t.has_files && takeFiles && (t.files_reachable ? <Badge tone="good">Files found</Badge> : <Badge tone="warn">Files not found</Badge>)}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
            <div>
              <Button variant="primary" loading={run.isPending} onClick={() => run.mutate()}>
                Import {monitoredOnly ? preview.monitored : preview.titles.length} titles
              </Button>
            </div>
          </div>
        )}
      </Panel>
    </Section>
  )
}

type ScanFolder = { name: string; title: string; year: number; videos: number; size_bytes: number; item_id: number; item_title: string; known_files: number }
type ScanPreview = { root: { id: number; path: string; media_type: string }; folders: ScanFolder[]; with_new_files: number; metadata_configured: boolean }

function FolderScan() {
  const qc = useQueryClient()
  const opts = useLibraryOptions()
  const roots: RootFolder[] = (opts.data?.roots ?? []).filter((r) => r.backend_kind === 'local')
  const [root, setRoot] = useState('')
  const [preset, setPreset] = useState('')
  const [preview, setPreview] = useState<ScanPreview | null>(null)
  const [picked, setPicked] = useState<Set<string>>(new Set())
  const rootID = Number(root || roots[0]?.id || 0)
  const look = useMutation({
    mutationFn: () => api.post<ScanPreview>('/import/scan/preview', { root_folder_id: rootID }),
    onSuccess: (d) => (setPreview(d), setPicked(new Set(d.folders.filter((f) => f.known_files < f.videos).map((f) => f.name)))),
    onError: (e) => notify.error(errorMessage(e)),
  })
  const run = useMutation({
    mutationFn: () => api.post('/import/scan/run', { root_folder_id: rootID, preset_id: preset ? Number(preset) : null, folders: [...picked] }),
    onSuccess: () => (void qc.invalidateQueries({ queryKey: ['import-status'] }), setPreview(null), notify.info('Scan started')),
    onError: (e) => notify.error(errorMessage(e)),
  })
  const toggle = (name: string, on: boolean) => {
    const next = new Set(picked)
    if (on) next.add(name)
    else next.delete(name)
    setPicked(next)
  }
  return (
    <Section title="From a folder" description="Finds films and series already sitting in a library folder and takes them on where they are. Each title needs its own folder, named after it.">
      <Panel className="flex flex-col gap-4 p-5">
        {roots.length === 0 ? (
          <Note>
            Add a library folder first, under{' '}
            <Link to="/settings/storage" className="font-medium text-accent hover:underline">
              Storage and folders
            </Link>
            .
          </Note>
        ) : (
          <>
            <div className="grid gap-4 sm:grid-cols-2">
              <Field label="Library folder">
                <Select value={String(rootID)} onChange={(e) => (setRoot(e.target.value), setPreview(null))}>
                  {roots.map((r) => (
                    <option key={r.id} value={r.id}>
                      {r.path} ({r.media_type === 'tv' ? 'series' : 'films'})
                    </option>
                  ))}
                </Select>
              </Field>
              <Field label="Quality preset for new titles">
                <Select value={preset} onChange={(e) => setPreset(e.target.value)}>
                  <option value="">The default preset</option>
                  {(opts.data?.presets ?? []).map((p) => (
                    <option key={p.id} value={p.id}>
                      {p.name}
                    </option>
                  ))}
                </Select>
              </Field>
            </div>
            <div>
              <Button loading={look.isPending} onClick={() => look.mutate()}>
                Look first
              </Button>
            </div>
          </>
        )}
        {preview && (
          <div className="flex flex-col gap-3 border-t border-line pt-4">
            {!preview.metadata_configured && <Note tone="warn">Titles are matched by looking them up, which needs a TMDB key. Add one under Metadata first.</Note>}
            {preview.folders.length === 0 ? (
              <p className="text-sm text-muted">No folders with video files were found in {preview.root.path}.</p>
            ) : (
              <>
                <p className="text-sm">
                  {preview.folders.length} folders with video, {preview.with_new_files} with files Marrow does not know yet.
                </p>
                <div className="max-h-80 overflow-y-auto rounded-xl border border-line">
                  <table className="w-full text-left text-[13px]">
                    <tbody className="divide-y divide-line">
                      {preview.folders.map((f) => {
                        const done = f.known_files >= f.videos
                        return (
                          <tr key={f.name} className={done ? 'text-muted' : ''}>
                            <td className="px-3 py-1.5">
                              <Checkbox checked={picked.has(f.name)} onChange={(on) => toggle(f.name, on)} label={f.name} />
                            </td>
                            <td className="px-3 py-1.5 text-right whitespace-nowrap text-muted">
                              {f.videos} {f.videos === 1 ? 'file' : 'files'} · {fmtBytes(f.size_bytes)} {done ? <Badge>Already here</Badge> : f.item_id ? <Badge tone="accent">New files</Badge> : null}
                            </td>
                          </tr>
                        )
                      })}
                    </tbody>
                  </table>
                </div>
                <div>
                  <Button variant="primary" loading={run.isPending} disabled={picked.size === 0 || !preview.metadata_configured} onClick={() => run.mutate()}>
                    Take on {picked.size} {picked.size === 1 ? 'folder' : 'folders'}
                  </Button>
                </div>
              </>
            )}
          </div>
        )}
      </Panel>
    </Section>
  )
}

export function ImportTools() {
  return (
    <div className="max-w-3xl">
      <ImportProgress />
      <ArrImport />
      <FolderScan />
      <Section title="Tools that talk to Radarr, Sonarr or Overseerr" description="Request bots, phone apps and dashboards written for those apps can be pointed at Marrow instead.">
        <Panel className="p-5 text-[13px] text-muted">
          <p>Give the tool one of these addresses in place of the original, with a Marrow API key (made under Account) as its API key:</p>
          <ul className="mt-2 space-y-1 font-mono text-ink">
            <li>{location.origin}/compat/radarr</li>
            <li>{location.origin}/compat/sonarr</li>
            <li>{location.origin}/compat/overseerr</li>
          </ul>
          <p className="mt-2">They answer the common parts of each API: looking titles up, listing, adding, removing, searching and requesting.</p>
        </Panel>
      </Section>
    </div>
  )
}
