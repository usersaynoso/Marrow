import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useEffect, useState } from 'react'

import { api, errorMessage, type Role } from '@/lib/api'
import { statusKey, useRuntime } from '@/lib/session'
import { Button, ErrorNote, Field, Input, Note, Panel, Section, Select, Spinner, Textarea, Toggle } from '@/ui/kit'
import { Advanced } from '@/ui/overlay'
import { notify } from '@/ui/toast'

type AuthConfig = {
  lan_trust: boolean
  lan_trust_user_id: number
  trusted_proxies: string[] | null
  proxy: { enabled: boolean; user_header: string; auto_provision: boolean; default_role: Role }
  oidc: { enabled: boolean; issuer: string; client_id: string; scopes: string[] | null; auto_provision: boolean; default_role: Role; button_label: string }
  oidc_client_secret: string
  argon2: { memory_kib: number; time: number; threads: number }
  session_days: number
}

const roleOptions: Role[] = ['viewer', 'requester', 'editor', 'admin']

export function AuthSettings() {
  const qc = useQueryClient()
  const rt = useRuntime()
  const q = useQuery({ queryKey: ['settings', 'auth'], queryFn: () => api.get<AuthConfig>('/settings/auth') })
  const [cfg, setCfg] = useState<AuthConfig | null>(null)
  const [proxies, setProxies] = useState('')
  useEffect(() => {
    if (q.data) {
      setCfg(q.data)
      setProxies((q.data.trusted_proxies ?? []).join('\n'))
    }
  }, [q.data])
  const save = useMutation({
    mutationFn: (c: AuthConfig) => api.put<AuthConfig>('/settings/auth', { ...c, trusted_proxies: proxies.split(/[\s,]+/).filter(Boolean) }),
    onSuccess: (data) => {
      qc.setQueryData(['settings', 'auth'], data)
      void qc.invalidateQueries({ queryKey: statusKey })
      notify.success('Authentication settings saved')
    },
  })
  if (!cfg) {
    return (
      <div className="flex justify-center p-8">
        <Spinner />
      </div>
    )
  }
  const set = (patch: Partial<AuthConfig>) => setCfg({ ...cfg, ...patch })
  const callback = `${location.origin}/api/v1/auth/oidc/callback`

  return (
    <form
      onSubmit={(e) => {
        e.preventDefault()
        save.mutate(cfg)
      }}
    >
      <Section title="Home network trust" description="Good for a single-user box. Sign-in is skipped from private addresses; anywhere else still needs credentials.">
        <Panel className="space-y-3 p-5">
          <Toggle label="Trust my home network" description="Requests from RFC 1918 and loopback addresses act as the admin who turned this on." checked={cfg.lan_trust} onChange={(on) => set({ lan_trust: on })} />
          {cfg.lan_trust && <Note tone="warn">If Marrow sits behind a reverse proxy or tunnel, list that proxy below. Otherwise visitors arriving through it are refused rather than trusted, which is the safe default.</Note>}
        </Panel>
      </Section>

      <Section title="Single sign-on (OIDC)" description="Sign in through Authentik, Authelia, Keycloak, Pocket ID or any OpenID Connect provider.">
        <Panel className="space-y-4 p-5">
          <Toggle label="Enable SSO" checked={cfg.oidc.enabled} onChange={(on) => set({ oidc: { ...cfg.oidc, enabled: on } })} />
          {cfg.oidc.enabled && (
            <>
              <Field label="Issuer URL" hint="The provider's base URL. Marrow reads its discovery document from there.">
                <Input value={cfg.oidc.issuer} onChange={(e) => set({ oidc: { ...cfg.oidc, issuer: e.target.value } })} placeholder="https://auth.example.com/application/o/marrow/" />
              </Field>
              <div className="grid gap-3 sm:grid-cols-2">
                <Field label="Client ID">
                  <Input value={cfg.oidc.client_id} onChange={(e) => set({ oidc: { ...cfg.oidc, client_id: e.target.value } })} autoComplete="off" />
                </Field>
                <Field label="Client secret">
                  <Input type="password" value={cfg.oidc_client_secret} onChange={(e) => set({ oidc_client_secret: e.target.value })} autoComplete="off" />
                </Field>
              </div>
              <Field label="Redirect URL to register with your provider">
                <Input readOnly value={callback} className="font-mono text-xs" onFocus={(e) => e.target.select()} />
              </Field>
              <Toggle label="Create accounts on first sign-in" description="Off: only people you have added, or linked, can sign in." checked={cfg.oidc.auto_provision} onChange={(on) => set({ oidc: { ...cfg.oidc, auto_provision: on } })} />
              <Advanced>
                <Field label="Role for new accounts">
                  <Select value={cfg.oidc.default_role} onChange={(e) => set({ oidc: { ...cfg.oidc, default_role: e.target.value as Role } })}>
                    {roleOptions.map((r) => (
                      <option key={r}>{r}</option>
                    ))}
                  </Select>
                </Field>
                <Field label="Scopes" hint="Space separated.">
                  <Input value={(cfg.oidc.scopes ?? []).join(' ')} onChange={(e) => set({ oidc: { ...cfg.oidc, scopes: e.target.value.split(/\s+/).filter(Boolean) } })} />
                </Field>
                <Field label="Button label">
                  <Input value={cfg.oidc.button_label} onChange={(e) => set({ oidc: { ...cfg.oidc, button_label: e.target.value } })} />
                </Field>
              </Advanced>
            </>
          )}
        </Panel>
      </Section>

      <Section title="Reverse proxy" description="Tell Marrow which proxies sit in front of it. Forwarded addresses and sign-in headers are honoured only from these.">
        <Panel className="space-y-4 p-5">
          <Field
            label="Trusted proxy CIDRs"
            hint={
              rt?.in_container
                ? 'One per line. For a proxy or cloudflared container on the same Docker network, use that network\'s subnet, e.g. 172.18.0.0/16.'
                : 'One per line. For a proxy on this machine use 127.0.0.1; otherwise the proxy host\'s address.'
            }
          >
            <Textarea value={proxies} onChange={(e) => setProxies(e.target.value)} rows={3} placeholder={rt?.in_container ? '172.18.0.0/16' : '127.0.0.1'} spellCheck={false} />
          </Field>
          <Toggle
            label="Sign in by proxy header"
            description="Trust a username header set by an authenticating proxy such as Authelia or Authentik forward-auth."
            checked={cfg.proxy.enabled}
            onChange={(on) => set({ proxy: { ...cfg.proxy, enabled: on } })}
          />
          {cfg.proxy.enabled && (
            <>
              <Note tone="warn">Anyone who can reach Marrow from a trusted proxy address can claim any username. Keep the CIDR list as narrow as you can.</Note>
              <Toggle label="Create accounts on first sign-in" checked={cfg.proxy.auto_provision} onChange={(on) => set({ proxy: { ...cfg.proxy, auto_provision: on } })} />
              <Advanced>
                <Field label="Username header">
                  <Input value={cfg.proxy.user_header} onChange={(e) => set({ proxy: { ...cfg.proxy, user_header: e.target.value } })} />
                </Field>
                <Field label="Role for new accounts">
                  <Select value={cfg.proxy.default_role} onChange={(e) => set({ proxy: { ...cfg.proxy, default_role: e.target.value as Role } })}>
                    {roleOptions.map((r) => (
                      <option key={r}>{r}</option>
                    ))}
                  </Select>
                </Field>
              </Advanced>
            </>
          )}
        </Panel>
      </Section>

      <Section title="Sessions and password hashing">
        <Panel className="space-y-4 p-5">
          <Field label="Stay signed in for (days)" className="max-w-48">
            <Input type="number" min={1} max={365} value={cfg.session_days} onChange={(e) => set({ session_days: Number(e.target.value) })} />
          </Field>
          <Advanced label="Advanced: Argon2id cost">
            <p className="text-[13px] text-muted">Lower the memory on a constrained NAS if sign-in is slow. Existing passwords are re-hashed with the new cost at each person's next sign-in.</p>
            <div className="grid gap-3 sm:grid-cols-3">
              <Field label="Memory (MiB)">
                <Input type="number" min={8} max={1024} value={Math.round(cfg.argon2.memory_kib / 1024)} onChange={(e) => set({ argon2: { ...cfg.argon2, memory_kib: Number(e.target.value) * 1024 } })} />
              </Field>
              <Field label="Passes">
                <Input type="number" min={1} max={10} value={cfg.argon2.time} onChange={(e) => set({ argon2: { ...cfg.argon2, time: Number(e.target.value) } })} />
              </Field>
              <Field label="Threads">
                <Input type="number" min={1} max={16} value={cfg.argon2.threads} onChange={(e) => set({ argon2: { ...cfg.argon2, threads: Number(e.target.value) } })} />
              </Field>
            </div>
          </Advanced>
        </Panel>
      </Section>

      <div className="sticky bottom-0 flex flex-wrap items-center justify-end gap-3 py-3">
        <div className="min-w-0 flex-1">
          <ErrorNote>{save.error ? errorMessage(save.error) : null}</ErrorNote>
        </div>
        <Button type="submit" variant="primary" loading={save.isPending}>
          Save changes
        </Button>
      </div>
    </form>
  )
}
