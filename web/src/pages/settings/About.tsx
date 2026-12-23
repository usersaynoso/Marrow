import { useRuntime } from '@/lib/session'
import { useTheme } from '@/lib/theme'
import { Panel, Section } from '@/ui/kit'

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

export function About() {
  const rt = useRuntime()
  const { webgl2, flat } = useTheme()
  if (!rt) return null
  return (
    <>
      <Section title="This installation">
        <Panel>
          <dl className="divide-y divide-line">
            <Row label="Version">{rt.version}</Row>
            <Row label="Running as">{kindName[rt.kind] ?? rt.kind}</Row>
            {/* Service status only means something outside a container. */}
            {!rt.in_container && <Row label="Service manager">{serviceName[rt.service] ?? 'Started by hand'}</Row>}
            <Row label="Platform">
              {rt.os} / {rt.arch}
            </Row>
            <Row label="Interface">{flat ? (webgl2 ? 'Flat (reduced glass)' : 'Flat (no WebGL2 in this browser)') : 'Liquid glass (WebGL2)'}</Row>
          </dl>
        </Panel>
      </Section>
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
