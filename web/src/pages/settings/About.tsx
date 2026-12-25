import { agents } from '@/lib/credits'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Copy, Download, ExternalLink, RefreshCw, ScrollText } from 'lucide-react'
import { useEffect, useState } from 'react'

import { api, errorMessage } from '@/lib/api'
import { copyText } from '@/lib/clipboard'
import { fmtAgo, fmtBytes, fmtIsoDate } from '@/lib/format'
import { useMe, useRuntime } from '@/lib/session'
import { useTheme } from '@/lib/theme'
import { Badge, Button, ErrorNote, Field, IconButton, Note, Panel, Section, Select, Spinner, Toggle } from '@/ui/kit'
import { Notes } from '@/ui/notes'
import { Modal } from '@/ui/overlay'
import { notify } from '@/ui/toast'

const kindName: Record<string, string> = { docker: 'Docker container', podman: 'Podman container', kubernetes: 'Kubernetes pod', lxc: 'LXC container', bare: 'Installed on the host' }
const serviceName: Record<string, string> = { systemd: 'systemd service', launchd: 'launchd service', 'windows-service': 'Windows service' }

function Row({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <div className="flex justify-between gap-4 px-5 py-3 text-sm">
      <dt className="text-muted">{label}</dt>
      <dd className="text-right font-medium">{children}</dd>
    </div>
  )
}

type DesktopState = { autostart: boolean; autostart_supported: boolean; tray: boolean; tray_supported: boolean }

// What each system calls the place the icon lives.
const iconPlace: Record<string, string> = { darwin: 'menu bar', windows: 'notification area' }

/** Switches for Marrow as a program on this computer. Only the desktop app has them. */
function ThisComputer({ os }: { os: string }) {
  const qc = useQueryClient()
  const q = useQuery({ queryKey: ['desktop'], queryFn: () => api.get<DesktopState>('/desktop') })
  const save = useMutation({
    mutationFn: (change: Partial<Pick<DesktopState, 'autostart' | 'tray'>>) => api.put<DesktopState>('/desktop', change),
    onSuccess: (d, change) => {
      qc.setQueryData(['desktop'], d)
      notify.success(change.tray === undefined ? 'Saved' : 'Saved. The icon changes the next time Marrow starts.')
    },
    onError: (e) => notify.error(errorMessage(e)),
  })
  const place = iconPlace[os] ?? 'system tray'
  return (
    <Section title="This computer" description="How Marrow behaves as a program on the computer it runs on.">
      <Panel className="space-y-4 p-5">
        {!q.data ? (
          q.error ? (
            <ErrorNote>{errorMessage(q.error)}</ErrorNote>
          ) : (
            <Spinner />
          )
        ) : (
          <>
            {q.data.autostart_supported && (
              <Toggle
                label="Start Marrow when I sign in"
                description="Marrow starts quietly in the background when you sign in to this computer."
                checked={q.data.autostart}
                disabled={save.isPending}
                onChange={(on) => save.mutate({ autostart: on })}
              />
            )}
            {q.data.tray_supported && (
              <Toggle
                label={`Show the Marrow icon in the ${place}`}
                description="The icon opens Marrow and lets you quit it. Without it, Marrow keeps running out of sight; open it again from your applications."
                checked={q.data.tray}
                disabled={save.isPending}
                onChange={(on) => save.mutate({ tray: on })}
              />
            )}
          </>
        )}
      </Panel>
    </Section>
  )
}

type Step = { text: string; command: string }
type How = { intro: string; guides: { title: string; steps: Step[] }[] }
type Release = { version: string; beta: boolean; page: string; published: string; file: string; file_url: string; file_size: number; how: How | null }
type ReleaseNote = { version: string; beta: boolean; published: string; page: string; body: string }
type UpdateStatus = { current: string; channel: 'stable' | 'beta'; checked_at: number; latest: Release | null; available: boolean; error: string; notes?: ReleaseNote[] }

/** A command to run by hand, with a button that copies it. */
function Command({ command }: { command: string }) {
  return (
    <div className="mt-1.5 flex items-center gap-1.5">
      <pre className="min-w-0 flex-1 overflow-x-auto rounded-xl bg-raised p-3 font-mono text-[13px] text-ink">{command}</pre>
      <IconButton label={`Copy ${command}`} onClick={() => void copyText(command).then((copied) => (copied ? notify.success('Copied') : notify.error('Could not copy', 'Select the command and copy it by hand.')))}>
        <Copy />
      </IconButton>
    </div>
  )
}

/** The steps to a newer version, one list for each way Marrow may be installed here. */
function Steps({ how }: { how: How }) {
  return (
    <div className="space-y-4 text-[13px] text-muted">
      {how.intro && <p>{how.intro}</p>}
      {how.guides.map((g) => (
        <section key={g.title} className="space-y-2">
          {g.title && <h3 className="text-sm font-medium text-ink">{g.title}</h3>}
          <ol className="list-decimal space-y-2 pl-5">
            {g.steps.map((s) => (
              <li key={s.text}>
                {s.text}
                {s.command && <Command command={s.command} />}
              </li>
            ))}
          </ol>
        </section>
      ))}
      <p>
        That is all. Marrow updates its own database the first time the new version starts, and keeps your library and settings.{' '}
        <a href="https://github.com/usersaynoso/Marrow/blob/main/docs/updating.md" target="_blank" rel="noreferrer" className="font-medium text-accent hover:underline">
          More about updating
        </a>
      </p>
    </div>
  )
}

/** Whether a newer Marrow is out, on the channel the admin chose, and how to get it on this computer. */
function Updates() {
  const qc = useQueryClient()
  const q = useQuery({ queryKey: ['updates'], queryFn: () => api.get<UpdateStatus>('/updates') })
  const done = (d: UpdateStatus) => qc.setQueryData(['updates'], d)
  const check = useMutation({ mutationFn: () => api.post<UpdateStatus>('/updates/check'), onSuccess: done, onError: (e) => notify.error('Could not check', errorMessage(e)) })
  const channel = useMutation({ mutationFn: (c: string) => api.put<UpdateStatus>('/updates', { channel: c }), onSuccess: done, onError: (e) => notify.error('Could not save', errorMessage(e)) })
  // Nothing has been looked up since Marrow started: look once, now that someone is asking.
  const never = q.data?.checked_at === 0
  const { mutate: checkNow, isPending, isIdle } = check
  useEffect(() => {
    if (never && isIdle) checkNow()
  }, [never, isIdle, checkNow])
  const d = q.data
  const busy = isPending || channel.isPending
  const r = d?.latest
  const [showNotes, setShowNotes] = useState(false)
  const notes = d?.notes ?? []
  return (
    <Section title="Updates" description="Marrow looks for a newer release twice a day. It tells you; it does not install anything by itself.">
      <Panel className="space-y-4 p-5">
        {!d ? (
          q.error ? (
            <ErrorNote>{errorMessage(q.error)}</ErrorNote>
          ) : (
            <Spinner />
          )
        ) : (
          <>
            <div className="flex flex-wrap items-end gap-3">
              <Field label="Releases to follow" hint={d.channel === 'beta' ? 'Every release, as soon as it is out, including ones still being tested.' : 'Only releases marked as finished. Slower, steadier.'} className="min-w-56 flex-1">
                <Select value={d.channel} disabled={busy} onChange={(e) => channel.mutate(e.target.value)}>
                  <option value="stable">Stable</option>
                  <option value="beta">Beta</option>
                </Select>
              </Field>
              <Button icon={<RefreshCw />} loading={isPending} disabled={busy} onClick={() => checkNow()}>
                Check now
              </Button>
            </div>
            {d.error ? (
              <Note tone="warn">{d.error}.</Note>
            ) : d.checked_at === 0 ? (
              <p className="text-sm text-muted">Checking…</p>
            ) : d.available && r ? (
              <div className="space-y-3">
                <p className="flex flex-wrap items-center gap-2 text-sm font-medium">
                  Marrow {r.version} is out. You have {d.current}.{r.beta && <Badge tone="warn">Beta</Badge>}
                </p>
                {r.how ? <Steps how={r.how} /> : <p className="text-[13px] text-muted">This release has no ready-made download for this computer. The release page lists every file.</p>}
                <div className="flex flex-wrap gap-2.5">
                  {/* With more than one guide the right file depends on which applies, so the steps fetch it. */}
                  {r.file_url && r.how?.guides.length === 1 && (
                    <a href={r.file_url} rel="noreferrer">
                      <Button variant="primary" icon={<Download />}>
                        Download {r.version} ({fmtBytes(r.file_size)})
                      </Button>
                    </a>
                  )}
                  <Button icon={<ScrollText />} onClick={() => setShowNotes(true)}>
                    What is new
                  </Button>
                </div>
              </div>
            ) : (
              <p className="text-sm">{r ? `You have the newest ${d.channel} release (${r.version}).` : d.channel === 'stable' ? 'No stable release has been published yet. Beta has every release so far.' : 'No release has been published yet.'}</p>
            )}
            {d.checked_at > 0 && <p className="text-[13px] text-muted">Last checked {fmtAgo(d.checked_at)}.</p>}
          </>
        )}
      </Panel>
      <Modal
        open={showNotes}
        onClose={() => setShowNotes(false)}
        wide
        title="What is new"
        description={d && notes.length > 1 ? `${notes.length} releases since ${d.current}, newest first.` : undefined}
        footer={
          <>
            {r && (
              <a href={r.page} target="_blank" rel="noreferrer">
                <Button variant="quiet" icon={<ExternalLink />}>
                  Open on GitHub
                </Button>
              </a>
            )}
            <Button variant="primary" onClick={() => setShowNotes(false)}>
              Close
            </Button>
          </>
        }
      >
        {notes.length === 0 ? (
          <p className="text-sm text-muted">No release notes were found. The release page on GitHub has the details.</p>
        ) : (
          <div className="max-h-[60vh] divide-y divide-line overflow-y-auto pr-1">
            {notes.map((n) => (
              <section key={n.version} className="py-4 first:pt-0 last:pb-0">
                <h3 className="mb-2 flex flex-wrap items-center gap-2 text-[15px] font-semibold">
                  Marrow {n.version}
                  {n.beta && <Badge tone="warn">Beta</Badge>}
                  {n.published && <span className="text-[13px] font-normal text-muted">{fmtIsoDate(n.published)}</span>}
                </h3>
                {n.body ? <Notes body={n.body} /> : <p className="text-sm text-muted">This release came without notes.</p>}
              </section>
            ))}
          </div>
        )}
      </Modal>
    </Section>
  )
}

export function About() {
  const rt = useRuntime()
  const { can } = useMe()
  const { webgl2, flat } = useTheme()
  if (!rt) return null
  return (
    <>
      <Section title="This installation">
        <Panel>
          <dl className="divide-y divide-line">
            <Row label="Version">{rt.version}</Row>
            <Row label="Running as">{rt.desktop ? 'Desktop app' : (kindName[rt.kind] ?? rt.kind)}</Row>
            {/* Service status only means something outside a container. */}
            {!rt.in_container && !rt.desktop && <Row label="Service manager">{serviceName[rt.service] ?? 'Started by hand'}</Row>}
            <Row label="Platform">
              {rt.os} / {rt.arch}
            </Row>
            <Row label="Interface">{flat ? (webgl2 ? 'Flat (reduced glass)' : 'Flat (no WebGL2 in this browser)') : 'Liquid glass (WebGL2)'}</Row>
          </dl>
        </Panel>
      </Section>
      {can('admin') && <Updates />}
      {rt.desktop && can('admin') && <ThisComputer os={rt.os} />}
      <Section title="Recovery">
        <Panel className="space-y-2 p-5 text-sm">
          <p>If nobody can sign in, reset the admin account from the machine Marrow runs on:</p>
          <pre className="overflow-x-auto rounded-xl bg-raised p-3 font-mono text-[13px]">{rt.in_container ? 'docker exec -it marrow marrow auth reset' : 'marrowctl auth reset'}</pre>
          <p className="text-[13px] text-muted">It sets a new password, removes two-factor from that account and is recorded in the audit log.</p>
        </Panel>
      </Section>
      <Section title="Credits">
        <Panel className="space-y-2 p-5 text-[13px] text-muted">
          <p>Written with {agents.join(', ')}.</p>
          <p>Interface glass by Liquid Glass UI (MIT, Bilal Abdullah Gürşen). Film and series data from TMDB and TheTVDB, using your own API keys. Marrow is not endorsed or certified by either.</p>
          <p>Marrow uses Trakt but is not endorsed or certified by Trakt.</p>
        </Panel>
      </Section>
    </>
  )
}
