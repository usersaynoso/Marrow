import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Copy, Monitor, Moon, Plus, Sun, Trash2 } from 'lucide-react'
import { useMemo, useState, type FormEvent } from 'react'
import { renderSVG } from 'uqr'

import { api, errorMessage, type Account as AccountT } from '@/lib/api'
import { copyText } from '@/lib/clipboard'
import { MIN_PASSWORD, PASSWORD_HINT, PASSWORD_TOO_SHORT } from '@/lib/password'
import { statusKey, useMe, useStatus } from '@/lib/session'
import { setShortcutsEnabled, useShortcutsEnabled } from '@/lib/shortcuts'
import { useTheme, type ThemeMode } from '@/lib/theme'
import { Badge, Button, ErrorNote, Field, IconButton, Input, Note, Panel, Section, Select, Tabs, Toggle } from '@/ui/kit'
import { Modal } from '@/ui/overlay'
import { notify } from '@/ui/toast'

import { TraktAccount } from './Trakt'
import { fmtDate } from './util'

type ApiKey = { id: number; name: string; prefix: string; scope: string; created_at: number; last_used_at: number | null; key?: string }

function Appearance() {
  const { mode, setMode, reducedGlass, setReducedGlass, webgl2 } = useTheme()
  const save = useMutation({ mutationFn: (patch: Partial<AccountT>) => api.patch('/me', patch), onError: (e) => notify.error('Could not save', errorMessage(e)) })
  return (
    <Section title="Appearance" description="Saved to your account and applied on every device you sign in on.">
      <Panel className="space-y-5 p-5">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div>
            <p className="text-sm font-medium">Theme</p>
            <p className="text-[13px] text-muted">Auto follows your device, and switches live when it does.</p>
          </div>
          <Tabs<ThemeMode>
            label="Theme"
            value={mode}
            onChange={(m) => {
              setMode(m)
              save.mutate({ theme_mode: m })
            }}
            options={[
              { value: 'auto', label: 'Auto', icon: <Monitor /> },
              { value: 'light', label: 'Light', icon: <Sun /> },
              { value: 'dark', label: 'Dark', icon: <Moon /> },
            ]}
          />
        </div>
        <Toggle
          label="Reduced glass"
          description="Flat surfaces with no WebGL. Kinder to low-power devices and remote sessions."
          checked={reducedGlass}
          onChange={(on) => {
            setReducedGlass(on)
            save.mutate({ reduced_glass: on })
          }}
        />
        {!webgl2 && <Note tone="warn">This browser has no WebGL2, so Marrow is already using flat surfaces.</Note>}
      </Panel>
    </Section>
  )
}

function Keyboard() {
  const on = useShortcutsEnabled()
  return (
    <Section title="Keyboard" description="Kept in this browser only.">
      <Panel className="p-5">
        <Toggle label="Keyboard shortcuts" description="Single keys that act on a page, such as E to edit a title. They do nothing while you are typing." checked={on} onChange={setShortcutsEnabled} />
      </Panel>
    </Section>
  )
}

function Profile() {
  const { account, can } = useMe()
  const qc = useQueryClient()
  const admin = can('admin')
  const [username, setUsername] = useState(account?.username ?? '')
  const [name, setName] = useState(account?.display_name ?? '')
  const save = useMutation({
    mutationFn: () => api.patch('/me', { display_name: name, ...(admin && username.trim() !== account?.username ? { username: username.trim() } : {}) }),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: statusKey })
      notify.success('Profile saved')
    },
    onError: (e) => notify.error('Could not save', errorMessage(e)),
  })
  return (
    <Section title="Profile">
      <Panel className="p-5">
        <form
          className="flex flex-wrap items-end gap-3"
          onSubmit={(e) => {
            e.preventDefault()
            save.mutate()
          }}
        >
          <Field label="Username" className="w-48">
            <Input value={username} onChange={(e) => setUsername(e.target.value)} disabled={!admin} autoComplete="username" required />
          </Field>
          <Field label="Display name" className="min-w-48 flex-1">
            <Input value={name} onChange={(e) => setName(e.target.value)} />
          </Field>
          <Button type="submit" loading={save.isPending}>
            Save
          </Button>
        </form>
        <p className="mt-3 text-[13px] text-muted">{admin ? 'You sign in with your username. Changing it does not sign you out.' : 'An admin can change your username.'}</p>
      </Panel>
    </Section>
  )
}

function Password() {
  const { account } = useMe()
  const [current, setCurrent] = useState('')
  const [next, setNext] = useState('')
  const [again, setAgain] = useState('')
  const change = useMutation({
    mutationFn: () => api.post('/me/password', { current, new: next }),
    onSuccess: () => {
      setCurrent('')
      setNext('')
      setAgain('')
      notify.success('Password changed', 'Your other sessions were signed out.')
    },
  })
  const tooShort = next !== '' && next.length < MIN_PASSWORD
  const mismatch = again !== '' && again !== next
  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (!tooShort && again === next) change.mutate()
  }
  return (
    <Section title="Password">
      <Panel className="p-5">
        <form onSubmit={submit} className="flex flex-wrap items-start gap-3">
          {account?.has_password && (
            <Field label="Current password" className="min-w-48 flex-1">
              <Input type="password" value={current} onChange={(e) => setCurrent(e.target.value)} autoComplete="current-password" required />
            </Field>
          )}
          <Field label="New password" className="min-w-48 flex-1" error={tooShort ? PASSWORD_TOO_SHORT : null} hint={PASSWORD_HINT}>
            <Input type="password" value={next} onChange={(e) => setNext(e.target.value)} autoComplete="new-password" required />
          </Field>
          <Field label="Confirm new password" className="min-w-48 flex-1" error={mismatch ? 'The passwords do not match.' : null}>
            <Input type="password" value={again} onChange={(e) => setAgain(e.target.value)} autoComplete="new-password" required />
          </Field>
          <Button type="submit" loading={change.isPending} disabled={tooShort || next === '' || again !== next} className="mt-[26px]">
            {account?.has_password ? 'Change password' : 'Set password'}
          </Button>
        </form>
        <div className="mt-3">
          <ErrorNote>{change.error ? errorMessage(change.error) : null}</ErrorNote>
        </div>
      </Panel>
    </Section>
  )
}

function TwoFactor() {
  const { account } = useMe()
  const qc = useQueryClient()
  const [enrol, setEnrol] = useState<{ secret: string; uri: string } | null>(null)
  const [code, setCode] = useState('')
  const done = () => qc.invalidateQueries({ queryKey: statusKey })
  const begin = useMutation({ mutationFn: () => api.post<{ secret: string; uri: string }>('/me/totp/begin'), onSuccess: setEnrol, onError: (e) => notify.error('Could not start', errorMessage(e)) })
  const confirm = useMutation({
    mutationFn: () => api.post('/me/totp/confirm', { code }),
    onSuccess: () => {
      setEnrol(null)
      setCode('')
      void done()
      notify.success('Two-factor is on')
    },
  })
  const disable = useMutation({
    mutationFn: () => api.del('/me/totp'),
    onSuccess: () => {
      void done()
      notify.success('Two-factor is off')
    },
  })
  const qr = useMemo(() => (enrol ? renderSVG(enrol.uri, { border: 2 }) : ''), [enrol])
  return (
    <Section title="Two-factor authentication" description="A six-digit code from an authenticator app, asked for after your password.">
      <Panel className="flex flex-wrap items-center justify-between gap-3 p-5">
        <div className="flex items-center gap-2 text-sm">Status {account?.totp_enabled ? <Badge tone="good">On</Badge> : <Badge>Off</Badge>}</div>
        {account?.totp_enabled ? (
          <Button variant="danger" loading={disable.isPending} onClick={() => disable.mutate()}>
            Turn off
          </Button>
        ) : (
          <Button loading={begin.isPending} onClick={() => begin.mutate()} disabled={!account?.has_password}>
            Set up
          </Button>
        )}
      </Panel>
      <Modal
        open={!!enrol}
        onClose={() => setEnrol(null)}
        title="Set up two-factor"
        description="Scan the code with your authenticator app, then enter the six digits it shows."
        footer={
          <>
            <Button variant="quiet" onClick={() => setEnrol(null)}>
              Cancel
            </Button>
            <Button variant="primary" loading={confirm.isPending} onClick={() => confirm.mutate()} disabled={code.replace(/\s/g, '').length < 6}>
              Turn on
            </Button>
          </>
        }
      >
        {enrol && (
          <div className="space-y-4">
            <div className="mx-auto size-48 overflow-hidden rounded-2xl bg-white p-1 [&_svg]:size-full" dangerouslySetInnerHTML={{ __html: qr }} role="img" aria-label="QR code for your authenticator app" />
            <Field label="Or type this key">
              <Input readOnly value={enrol.secret} className="font-mono" onFocus={(e) => e.target.select()} />
            </Field>
            <Field label="Six-digit code">
              <Input data-autofocus inputMode="numeric" autoComplete="one-time-code" maxLength={7} value={code} onChange={(e) => setCode(e.target.value)} />
            </Field>
            <ErrorNote>{confirm.error ? errorMessage(confirm.error) : null}</ErrorNote>
          </div>
        )}
      </Modal>
    </Section>
  )
}

function SingleSignOn() {
  const { data } = useStatus()
  const { account } = useMe()
  if (!data?.auth.oidc_enabled) return null
  return (
    <Section title="Single sign-on">
      <Panel className="flex flex-wrap items-center justify-between gap-3 p-5">
        <div className="flex items-center gap-2 text-sm">Identity {account?.oidc_linked ? <Badge tone="good">Linked</Badge> : <Badge>Not linked</Badge>}</div>
        <a href="/api/v1/auth/oidc/start?intent=link" className="inline-flex h-10 items-center rounded-full border border-line px-4.5 text-sm font-medium hover:bg-ink/5">
          {account?.oidc_linked ? 'Link a different identity' : 'Link my identity'}
        </a>
      </Panel>
    </Section>
  )
}

const scopes = [
  { value: 'read', label: 'Read: view the library and status', min: 'viewer' },
  { value: 'request', label: 'Request: also make requests', min: 'requester' },
  { value: 'admin', label: 'Admin: full control', min: 'admin' },
] as const

function ApiKeys() {
  const { can } = useMe()
  const qc = useQueryClient()
  const keys = useQuery({ queryKey: ['me', 'api-keys'], queryFn: () => api.get<ApiKey[]>('/me/api-keys') })
  const [open, setOpen] = useState(false)
  const [name, setName] = useState('')
  const [scope, setScope] = useState('read')
  const [fresh, setFresh] = useState<ApiKey | null>(null)
  const refetch = () => qc.invalidateQueries({ queryKey: ['me', 'api-keys'] })
  const create = useMutation({
    mutationFn: () => api.post<ApiKey>('/me/api-keys', { name, scope }),
    onSuccess: (k) => {
      setFresh(k)
      setName('')
      void refetch()
    },
  })
  const remove = useMutation({ mutationFn: (id: number) => api.del(`/me/api-keys/${id}`), onSuccess: refetch, onError: (e) => notify.error('Could not delete', errorMessage(e)) })
  const close = () => {
    setOpen(false)
    setFresh(null)
    create.reset()
  }
  return (
    <Section
      title="API keys"
      description="For scripts and other apps. A key can never do more than your own role allows."
      actions={
        <Button size="sm" icon={<Plus />} onClick={() => setOpen(true)}>
          New key
        </Button>
      }
    >
      <Panel className="overflow-x-auto">
        <table className="data">
          <thead>
            <tr>
              <th>Name</th>
              <th>Key</th>
              <th>Scope</th>
              <th>Created</th>
              <th>Last used</th>
              <th />
            </tr>
          </thead>
          <tbody>
            {keys.data?.map((k) => (
              <tr key={k.id}>
                <td className="font-medium">{k.name}</td>
                <td className="font-mono text-xs text-muted">{k.prefix}…</td>
                <td>
                  <Badge tone={k.scope === 'admin' ? 'warn' : 'neutral'}>{k.scope}</Badge>
                </td>
                <td className="text-muted">{fmtDate(k.created_at)}</td>
                <td className="text-muted">{k.last_used_at ? fmtDate(k.last_used_at) : 'Never'}</td>
                <td className="text-right">
                  <IconButton label={`Delete key ${k.name}`} onClick={() => remove.mutate(k.id)}>
                    <Trash2 />
                  </IconButton>
                </td>
              </tr>
            ))}
            {keys.data?.length === 0 && (
              <tr>
                <td colSpan={6} className="py-8 text-center text-muted">
                  No API keys yet.
                </td>
              </tr>
            )}
          </tbody>
        </table>
      </Panel>
      <Modal
        open={open}
        onClose={close}
        title={fresh ? 'Copy your key now' : 'New API key'}
        description={fresh ? 'This is the only time it is shown.' : undefined}
        footer={
          fresh ? (
            <Button variant="primary" onClick={close}>
              Done
            </Button>
          ) : (
            <>
              <Button variant="quiet" onClick={close}>
                Cancel
              </Button>
              <Button variant="primary" loading={create.isPending} disabled={!name.trim()} onClick={() => create.mutate()}>
                Create key
              </Button>
            </>
          )
        }
      >
        {fresh ? (
          <div className="flex items-center gap-2">
            <Input readOnly value={fresh.key} className="font-mono text-xs" onFocus={(e) => e.target.select()} />
            <IconButton
              label="Copy key"
              onClick={() => {
                void copyText(fresh.key ?? '').then((copied) => (copied ? notify.success('Copied') : notify.error('Could not copy', 'Select the key and copy it by hand.')))
              }}
            >
              <Copy />
            </IconButton>
          </div>
        ) : (
          <div className="space-y-4">
            <Field label="Name" hint="What will use this key, e.g. Home Assistant.">
              <Input data-autofocus value={name} onChange={(e) => setName(e.target.value)} />
            </Field>
            <Field label="Scope">
              <Select value={scope} onChange={(e) => setScope(e.target.value)}>
                {scopes
                  .filter((s) => can(s.min))
                  .map((s) => (
                    <option key={s.value} value={s.value}>
                      {s.label}
                    </option>
                  ))}
              </Select>
            </Field>
            <ErrorNote>{create.error ? errorMessage(create.error) : null}</ErrorNote>
          </div>
        )}
      </Modal>
    </Section>
  )
}

export function Account() {
  const { via } = useMe()
  return (
    <>
      {via === 'lan' && (
        <div className="mb-6">
          <Note tone="accent">You are signed in automatically because this device is on the trusted home network.</Note>
        </div>
      )}
      <Appearance />
      <Keyboard />
      <Profile />
      <Password />
      <TwoFactor />
      <SingleSignOn />
      <TraktAccount />
      <ApiKeys />
    </>
  )
}
