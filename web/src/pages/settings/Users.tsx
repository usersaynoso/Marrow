import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Pencil, Plus, Trash2 } from 'lucide-react'
import { useState } from 'react'

import { api, errorMessage, type Account, type Role } from '@/lib/api'
import { MIN_PASSWORD, PASSWORD_HINT, PASSWORD_TOO_SHORT } from '@/lib/password'
import { useMe, useStatus } from '@/lib/session'
import { Badge, Button, Checkbox, ErrorNote, Field, IconButton, Input, Panel, Section, Select, Spinner } from '@/ui/kit'
import { Advanced, Drawer } from '@/ui/overlay'
import { notify } from '@/ui/toast'

import { fmtDate } from './util'

const roles: { value: Role; label: string; help: string }[] = [
  { value: 'viewer', label: 'Viewer', help: 'Can browse the library and portal.' },
  { value: 'requester', label: 'Requester', help: 'Can also ask for films and shows, within a quota.' },
  { value: 'editor', label: 'Editor', help: 'Can also add, edit and search for media.' },
  { value: 'admin', label: 'Admin', help: 'Full control, including settings and users.' },
]

type Draft = {
  id?: number
  username: string
  display_name: string
  role: Role
  password: string
  quota: string
  quota_days: string
  auto_approve: boolean
  disabled: boolean
  oidc_rebind_allowed: boolean
  oidc_linked: boolean
  totp_enabled: boolean
}

const blank: Draft = { username: '', display_name: '', role: 'requester', password: '', quota: '', quota_days: '7', auto_approve: false, disabled: false, oidc_rebind_allowed: false, oidc_linked: false, totp_enabled: false }

const toDraft = (u: Account): Draft => ({
  id: u.id,
  username: u.username,
  display_name: u.display_name,
  role: u.role,
  password: '',
  quota: u.request_quota === null ? '' : String(u.request_quota),
  quota_days: String(u.quota_days),
  auto_approve: u.auto_approve,
  disabled: u.disabled,
  oidc_rebind_allowed: u.oidc_rebind_allowed,
  oidc_linked: u.oidc_linked,
  totp_enabled: u.totp_enabled,
})

export function UsersSection() {
  const qc = useQueryClient()
  const { account } = useMe()
  const { data: status } = useStatus()
  const users = useQuery({ queryKey: ['users'], queryFn: () => api.get<Account[]>('/users') })
  const [draft, setDraft] = useState<Draft | null>(null)
  const set = (patch: Partial<Draft>) => setDraft((d) => (d ? { ...d, ...patch } : d))
  const refetch = () => qc.invalidateQueries({ queryKey: ['users'] })

  const save = useMutation({
    mutationFn: async (d: Draft) => {
      const quota = d.quota.trim() === '' ? null : Number(d.quota)
      const patch = {
        username: d.username.trim(),
        display_name: d.display_name,
        role: d.role,
        auto_approve: d.auto_approve,
        disabled: d.disabled,
        oidc_rebind_allowed: d.oidc_rebind_allowed,
        quota_days: Number(d.quota_days) || 7,
        ...(quota === null ? { clear_quota: true } : { request_quota: quota }),
      }
      if (d.id) {
        await api.patch(`/users/${d.id}`, patch)
        if (d.password) await api.post(`/users/${d.id}/password`, { password: d.password })
      } else {
        const created = await api.post<Account>('/users', { username: d.username, display_name: d.display_name, role: d.role, password: d.password })
        await api.patch(`/users/${created.id}`, patch)
      }
    },
    onSuccess: () => {
      void refetch()
      setDraft(null)
      notify.success('User saved')
    },
  })
  const remove = useMutation({ mutationFn: (id: number) => api.del(`/users/${id}`), onSuccess: refetch, onError: (e) => notify.error('Could not delete', errorMessage(e)) })
  const resetTotp = useMutation({
    mutationFn: (id: number) => api.del(`/users/${id}/totp`),
    onSuccess: () => {
      void refetch()
      set({ totp_enabled: false })
      notify.success('Two-factor removed')
    },
  })

  return (
    <Section
      title="Users"
      actions={
        <Button size="sm" icon={<Plus />} onClick={() => setDraft(blank)}>
          Add user
        </Button>
      }
    >
      <Panel className="overflow-x-auto">
        {users.isLoading ? (
          <div className="flex justify-center p-8">
            <Spinner />
          </div>
        ) : (
          <table className="data">
            <thead>
              <tr>
                <th>User</th>
                <th>Role</th>
                <th>Sign-in</th>
                <th>Request quota</th>
                <th>Added</th>
                <th />
              </tr>
            </thead>
            <tbody>
              {users.data?.map((u) => (
                <tr key={u.id}>
                  <td>
                    <span className="font-medium">{u.display_name || u.username}</span>
                    {u.display_name && <span className="ml-2 text-muted">{u.username}</span>}
                    {u.disabled && <Badge tone="bad" className="ml-2">Disabled</Badge>}
                  </td>
                  <td className="capitalize">{u.role}</td>
                  <td>
                    <span className="flex flex-wrap gap-1">
                      {u.has_password && <Badge>Password</Badge>}
                      {u.totp_enabled && <Badge tone="good">2FA</Badge>}
                      {u.oidc_linked && <Badge tone="accent">SSO</Badge>}
                    </span>
                  </td>
                  <td className="text-muted">{u.request_quota === null ? 'Unlimited' : `${u.request_quota} per ${u.quota_days} days`}</td>
                  <td className="text-muted">{fmtDate(u.created_at)}</td>
                  <td className="text-right whitespace-nowrap">
                    <IconButton label={`Edit ${u.username}`} onClick={() => setDraft(toDraft(u))}>
                      <Pencil />
                    </IconButton>
                    <IconButton
                      label={`Delete ${u.username}`}
                      disabled={u.id === account?.id}
                      onClick={() => {
                        if (confirm(`Delete ${u.username}? Their requests and API keys go too.`)) remove.mutate(u.id)
                      }}
                    >
                      <Trash2 />
                    </IconButton>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </Panel>

      <Drawer
        open={!!draft}
        onClose={() => setDraft(null)}
        title={draft?.id ? `Edit ${draft.username}` : 'Add user'}
        footer={
          <>
            <Button variant="quiet" onClick={() => setDraft(null)}>
              Cancel
            </Button>
            <Button variant="primary" loading={save.isPending} disabled={!draft?.username} onClick={() => draft && save.mutate(draft)}>
              Save
            </Button>
          </>
        }
      >
        {draft && (
          <div className="space-y-4">
            <Field label="Username">
              <Input data-autofocus value={draft.username} onChange={(e) => set({ username: e.target.value })} autoComplete="off" />
            </Field>
            <Field label="Display name">
              <Input value={draft.display_name} onChange={(e) => set({ display_name: e.target.value })} />
            </Field>
            <Field label="Role" hint={roles.find((r) => r.value === draft.role)?.help}>
              <Select value={draft.role} onChange={(e) => set({ role: e.target.value as Role })}>
                {roles.map((r) => (
                  <option key={r.value} value={r.value}>
                    {r.label}
                  </option>
                ))}
              </Select>
            </Field>
            <Field label={draft.id ? 'New password' : 'Password'} error={draft.password && draft.password.length < MIN_PASSWORD ? PASSWORD_TOO_SHORT : null} hint={draft.id ? 'Leave empty to keep the current one.' : `${PASSWORD_HINT} Leave empty for an account that only signs in through SSO or your proxy.`}>
              <Input type="password" value={draft.password} onChange={(e) => set({ password: e.target.value })} autoComplete="new-password" />
            </Field>
            <div className="grid grid-cols-2 gap-3">
              <Field label="Request quota" hint="Empty means unlimited.">
                <Input type="number" min={0} value={draft.quota} onChange={(e) => set({ quota: e.target.value })} />
              </Field>
              <Field label="Per how many days">
                <Input type="number" min={1} value={draft.quota_days} onChange={(e) => set({ quota_days: e.target.value })} />
              </Field>
            </div>
            <Checkbox checked={draft.auto_approve} onChange={(on) => set({ auto_approve: on })} label="Approve this person's requests automatically" />
            {draft.id && <Checkbox checked={draft.disabled} onChange={(on) => set({ disabled: on })} label="Disable this account" />}
            {draft.id && (
              <Advanced label="Recovery">
                {draft.totp_enabled ? (
                  <Button variant="danger" size="sm" loading={resetTotp.isPending} onClick={() => draft.id && resetTotp.mutate(draft.id)}>
                    Remove two-factor
                  </Button>
                ) : (
                  <p className="text-[13px] text-muted">Two-factor is not set up for this account.</p>
                )}
                {status?.auth.oidc_enabled && (
                  <Checkbox
                    checked={draft.oidc_rebind_allowed}
                    onChange={(on) => set({ oidc_rebind_allowed: on })}
                    label={
                      <span>
                        Allow SSO re-bind
                        <span className="block text-[13px] text-muted">The next SSO sign-in with this username takes over the account. Use it when your identity provider was rebuilt. Turns itself off after one use.</span>
                      </span>
                    }
                  />
                )}
              </Advanced>
            )}
            <ErrorNote>{save.error ? errorMessage(save.error) : null}</ErrorNote>
          </div>
        )}
      </Drawer>
    </Section>
  )
}
