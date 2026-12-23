import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'

import { api, errorMessage } from '@/lib/api'
import { useMe, useRuntime } from '@/lib/session'
import { useTheme } from '@/lib/theme'
import { ErrorNote, Panel, Section, Spinner, Toggle } from '@/ui/kit'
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
      {rt.desktop && can('admin') && <ThisComputer os={rt.os} />}
      <Section title="Recovery">
        <Panel className="space-y-2 p-5 text-sm">
          <p>If nobody can sign in, reset the admin account from the machine Marrow runs on:</p>
          <pre className="overflow-x-auto rounded-xl bg-raised p-3 font-mono text-[13px]">{rt.in_container ? 'docker exec -it marrow marrow auth reset' : 'marrowctl auth reset'}</pre>
          <p className="text-[13px] text-muted">It sets a new password, removes two-factor from that account and is recorded in the audit log.</p>
        </Panel>
      </Section>
      <Section title="Credits">
        <Panel className="p-5 text-[13px] text-muted">Interface glass by Liquid Glass UI (MIT, Bilal Abdullah Gürşen). Film and series data from TMDB and TheTVDB, using your own API keys. Marrow is not endorsed or certified by either.</Panel>
      </Section>
    </>
  )
}
