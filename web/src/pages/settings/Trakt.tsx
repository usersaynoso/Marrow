import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Copy, ExternalLink, RefreshCw } from 'lucide-react'
import { useEffect, useState, type FormEvent } from 'react'
import { Link } from 'react-router'

import { api, ApiError, errorMessage } from '@/lib/api'
import { copyText } from '@/lib/clipboard'
import { fmtAgo, fmtClock, fmtIn } from '@/lib/format'
import { useMe } from '@/lib/session'
import { Badge, Button, ErrorNote, Field, Input, Note, Panel, Section, Spinner, Toggle } from '@/ui/kit'
import { Modal } from '@/ui/overlay'
import { notify } from '@/ui/toast'

type TraktLink = { name: string; linked_at: number; last_sync_at: number; pulled: number; pushed: number; needs_reconnect: boolean; retry_at: number; error: string; syncing: boolean }
type Status = { ready: boolean; off: boolean; has_app: boolean; link: TraktLink | null }
type Attempt = { id: string; user_code: string; verification_url: string; expires_in: number; interval: number }

const key = ['me', 'trakt']
const linkStyle = 'inline-flex h-10 items-center gap-2 rounded-full border border-line px-4.5 text-sm font-medium hover:bg-ink/5 [&_svg]:size-4'
const sentence = (s: string) => s.charAt(0).toUpperCase() + s.slice(1) + (s.endsWith('.') ? '' : '.')
const marks = (n: number) => `${n.toLocaleString('en-GB')} ${n === 1 ? 'mark' : 'marks'}`

/** Shows the code to enter on Trakt, and waits for it to be approved. */
function Connecting({ attempt, onAgain, again, onDone, onClose }: { attempt: Attempt; onAgain: () => void; again: boolean; onDone: () => void; onClose: () => void }) {
  const [left, setLeft] = useState(attempt.expires_in)
  useEffect(() => {
    const end = Date.now() + attempt.expires_in * 1000
    const t = setInterval(() => setLeft(Math.max(0, Math.ceil((end - Date.now()) / 1000))), 500)
    return () => clearInterval(t)
  }, [attempt])
  const check = useQuery({
    queryKey: ['trakt-link', attempt.id],
    queryFn: () => api.post<{ linked: boolean }>('/me/trakt/link/check', { id: attempt.id }),
    // It goes on while the tab is hidden: the person is on Trakt's page then.
    refetchInterval: (q) => (q.state.data?.linked || q.state.error instanceof ApiError ? false : attempt.interval * 1000),
    refetchIntervalInBackground: true,
    retry: false,
    gcTime: 0,
  })
  const linked = !!check.data?.linked
  useEffect(() => {
    if (linked) onDone()
  }, [linked, onDone])
  const failed = check.error instanceof ApiError ? sentence(check.error.message) : left === 0 ? 'The code has run out. Start again to get a new one.' : null
  return (
    <Modal
      open
      onClose={onClose}
      title="Connect to Trakt"
      description="Open Trakt, sign in and enter this code. Leave this page open: it carries on by itself."
      footer={
        <>
          <Button variant="quiet" onClick={onClose}>
            Cancel
          </Button>
          {failed && (
            <Button variant="primary" loading={again} onClick={onAgain}>
              Get a new code
            </Button>
          )}
        </>
      }
    >
      <div className="space-y-4">
        {failed ? (
          <ErrorNote>{failed}</ErrorNote>
        ) : (
          <>
            <div className="flex flex-wrap items-center justify-center gap-3">
              <p className="font-mono text-3xl font-semibold tracking-[0.15em] select-all" aria-label="Your code">
                {attempt.user_code}
              </p>
              <Button size="sm" icon={<Copy />} onClick={() => void copyText(attempt.user_code).then((ok) => (ok ? notify.success('Code copied') : notify.error('Could not copy', 'Select the code and copy it by hand.')))}>
                Copy
              </Button>
            </div>
            <div className="flex justify-center">
              <a href={attempt.verification_url} target="_blank" rel="noreferrer" className={linkStyle}>
                <ExternalLink /> Open Trakt
              </a>
            </div>
            <p className="text-center text-[13px] text-muted">
              Waiting for you to approve it. The code lasts another <span className="tabular-nums">{fmtClock(left)}</span>.
            </p>
          </>
        )}
      </div>
    </Modal>
  )
}

/** Someone's own Trakt account, under Settings, Account. */
export function TraktAccount() {
  const { can } = useMe()
  const qc = useQueryClient()
  const q = useQuery({
    queryKey: key,
    queryFn: () => api.get<Status>('/me/trakt'),
    refetchInterval: ({ state }) => {
      const l = state.data?.link
      return l && state.data?.ready && (l.syncing || (!l.last_sync_at && !l.error)) ? 2000 : false
    },
  })
  const [attempt, setAttempt] = useState<Attempt | null>(null)
  const [leaving, setLeaving] = useState(false)
  const begin = useMutation({ mutationFn: () => api.post<Attempt>('/me/trakt/link'), onSuccess: setAttempt, onError: (e) => notify.error('Could not start', sentence(errorMessage(e))) })
  const sync = useMutation({
    mutationFn: () => api.post('/me/trakt/sync'),
    onSuccess: () => qc.setQueryData<Status>(key, (s) => (s?.link ? { ...s, link: { ...s.link, syncing: true } } : s)),
    onError: (e) => notify.error('Could not sync', sentence(errorMessage(e))),
  })
  const leave = useMutation({
    mutationFn: () => api.del('/me/trakt'),
    onSuccess: () => {
      setLeaving(false)
      void qc.invalidateQueries({ queryKey: key })
      notify.success('Trakt disconnected')
    },
    onError: (e) => notify.error('Could not disconnect', sentence(errorMessage(e))),
  })
  const [done] = useState(() => () => {
    setAttempt(null)
    void qc.invalidateQueries({ queryKey: key })
    notify.success('Trakt connected', 'The first sync has started.')
  })

  const s = q.data
  const link = s?.link
  let body
  if (!s) body = q.error ? <ErrorNote>{errorMessage(q.error)}</ErrorNote> : <Spinner />
  else if (link)
    body = (
      <div className="space-y-4">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="min-w-0">
            <p className="flex flex-wrap items-center gap-2 text-sm">
              <span className="font-medium break-all">{link.name || 'Your Trakt account'}</span>
              {link.needs_reconnect ? <Badge tone="warn">Needs reconnecting</Badge> : <Badge tone="good">Connected</Badge>}
            </p>
            <p className="mt-1 text-[13px] text-muted">
              {link.syncing ? 'Syncing now.' : link.last_sync_at ? `Last synced ${fmtAgo(link.last_sync_at)}.` : 'Not synced yet.'} {marks(link.pulled)} came from Trakt and {marks(link.pushed)} went to it so far.
            </p>
          </div>
          <div className="flex flex-wrap gap-2.5">
            {link.needs_reconnect ? (
              <Button variant="primary" loading={begin.isPending} onClick={() => begin.mutate()} disabled={!s.ready}>
                Connect again
              </Button>
            ) : (
              <Button icon={<RefreshCw />} loading={sync.isPending || link.syncing} onClick={() => sync.mutate()} disabled={!s.ready || link.retry_at > 0}>
                Sync now
              </Button>
            )}
            <Button variant="danger" onClick={() => setLeaving(true)}>
              Disconnect
            </Button>
          </div>
        </div>
        {!s.ready && <Note tone="warn">{s.off ? 'An admin has switched Trakt off, so nothing is being synced.' : 'Trakt is no longer set up on this server, so nothing is being synced.'}</Note>}
        {link.error && !link.syncing && (
          <ErrorNote>
            {sentence(link.error)}
            {link.retry_at > 0 && ` It will try again ${fmtIn(link.retry_at)}.`}
          </ErrorNote>
        )}
      </div>
    )
  else if (s.ready)
    body = (
      <div className="flex flex-wrap items-center justify-between gap-3">
        <p className="flex items-center gap-2 text-sm">
          Status <Badge>Not connected</Badge>
        </p>
        <Button loading={begin.isPending} onClick={() => begin.mutate()}>
          Connect
        </Button>
      </div>
    )
  else
    body = (
      <p className="text-sm text-muted">
        {s.off ? 'Trakt is switched off on this server.' : 'Trakt needs an app set up before anyone can connect.'}{' '}
        {can('admin') ? (
          <Link to="/settings/trakt" className="font-medium text-accent hover:underline">
            {s.off ? 'Switch it on' : 'Set it up'}
          </Link>
        ) : (
          'An admin can change that.'
        )}
      </p>
    )
  return (
    <Section title="Trakt" description="Keeps what you have watched in step with your own Trakt account, both ways.">
      <Panel className="p-5">{body}</Panel>
      <p className="mt-2 text-xs text-muted">Marrow uses Trakt but is not endorsed or certified by Trakt.</p>
      {attempt && <Connecting key={attempt.id} attempt={attempt} again={begin.isPending} onAgain={() => begin.mutate()} onDone={done} onClose={() => setAttempt(null)} />}
      <Modal
        open={leaving}
        onClose={() => setLeaving(false)}
        title="Disconnect Trakt?"
        footer={
          <>
            <Button onClick={() => setLeaving(false)}>Cancel</Button>
            <Button variant="danger" loading={leave.isPending} onClick={() => leave.mutate()}>
              Disconnect
            </Button>
          </>
        }
      >
        <p className="text-sm text-muted">Syncing stops. Everything marked as watched stays marked, in Marrow and on Trakt.</p>
      </Modal>
    </Section>
  )
}

type Config = { enabled: boolean; client_id: string; client_secret: string; redirect_uri: string; built_in: boolean }

const oob = 'urn:ietf:wg:oauth:2.0:oob'
const code = 'rounded bg-ink/8 px-1.5 py-0.5 font-mono text-ink break-all'

/** For admins: whether Trakt is offered, and with which app. */
export function TraktSettings() {
  const qc = useQueryClient()
  const q = useQuery({ queryKey: ['settings', 'trakt'], queryFn: () => api.get<Config>('/settings/trakt') })
  const [v, setV] = useState<Config | null>(null)
  useEffect(() => {
    // Only to begin with, so that the switch does not undo what is being typed.
    if (q.data) setV((now) => now ?? q.data)
  }, [q.data])
  const save = useMutation({
    mutationFn: ({ next }: { next: Config; form: boolean }) => api.put<Config>('/settings/trakt', next),
    onSuccess: (d, { form }) => {
      qc.setQueryData(['settings', 'trakt'], d)
      void qc.invalidateQueries({ queryKey: key })
      setV((now) => (now && !form ? { ...now, enabled: d.enabled } : d))
      notify.success('Trakt settings saved')
    },
    onError: (e) => notify.error('Could not save', sentence(errorMessage(e))),
  })
  if (!v || !q.data) return q.error ? <ErrorNote>{errorMessage(q.error)}</ErrorNote> : <Spinner />
  const submit = (e: FormEvent) => {
    e.preventDefault()
    save.mutate({ next: v, form: true })
  }
  const changesApp = v.client_id.trim() !== q.data.client_id && (q.data.built_in || q.data.client_id !== '')
  return (
    <div className="max-w-2xl">
      <Section title="Trakt" description="Lets each person connect their own Trakt account, under Settings, Account. What they have watched then stays in step, both ways.">
        <Panel className="p-5">
          <Toggle label="Offer Trakt" description="Switched off, nobody can connect and nothing is synced. Connections are kept." checked={v.enabled} onChange={(enabled) => save.mutate({ next: { ...q.data, enabled }, form: false })} disabled={save.isPending} />
        </Panel>
      </Section>
      <Section title="Your own Trakt app" description={v.built_in ? 'Optional. This build of Marrow has a Trakt app of its own, used when these are empty.' : undefined}>
        <Panel className="p-5">
          <form onSubmit={submit} className="flex flex-col gap-4">
            {!v.built_in && !q.data.client_id && <Note tone="accent">This build of Marrow has no Trakt app of its own, so nobody can connect until you add one here.</Note>}
            <ol className="list-decimal space-y-1.5 pl-5 text-[13px] text-muted">
              <li>
                Create an app at{' '}
                <a href="https://trakt.tv/oauth/applications/new" target="_blank" rel="noreferrer" className="font-medium text-accent hover:underline">
                  trakt.tv/oauth/applications/new
                </a>
                .
              </li>
              <li>
                Enter <code className={code}>{oob}</code> as its redirect URI.
              </li>
              <li>Copy its client ID here. If Trakt gives you a client secret, copy that too.</li>
            </ol>
            <Field label="Client ID">
              <Input autoComplete="off" spellCheck={false} value={v.client_id} onChange={(e) => setV({ ...v, client_id: e.target.value })} />
            </Field>
            <Field label="Client secret (optional)" hint="Leave it empty if Trakt did not give you one.">
              <Input type="password" autoComplete="off" value={v.client_secret} onChange={(e) => setV({ ...v, client_secret: e.target.value })} />
            </Field>
            <Field label="Redirect URI" hint="It must match the one your app has on Trakt.">
              <Input autoComplete="off" spellCheck={false} value={v.redirect_uri} onChange={(e) => setV({ ...v, redirect_uri: e.target.value })} />
            </Field>
            {changesApp && <Note tone="warn">Everyone who has connected will have to connect again with the new app.</Note>}
            <div>
              <Button type="submit" variant="primary" loading={save.isPending}>
                Save
              </Button>
            </div>
          </form>
        </Panel>
      </Section>
      <p className="text-xs text-muted">Marrow uses Trakt but is not endorsed or certified by Trakt.</p>
    </div>
  )
}
