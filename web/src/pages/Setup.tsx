import { useMutation } from '@tanstack/react-query'
import { ArrowRight, ShieldCheck } from 'lucide-react'
import { useState, type FormEvent } from 'react'

import { api, errorMessage } from '@/lib/api'
import { MIN_PASSWORD, PASSWORD_HINT, PASSWORD_TOO_SHORT } from '@/lib/password'
import { useRefreshStatus, useStatus } from '@/lib/session'
import { Logo } from '@/shell/Shell'
import { Button, Card, ErrorNote, Field, Input, Note, Toggle } from '@/ui/kit'
import { PageTitle } from '@/ui/title'
import { Advanced } from '@/ui/overlay'

/** First-run wizard: create the admin account and choose how the LAN is treated. */
export function Setup() {
  const { data } = useStatus()
  const refresh = useRefreshStatus()
  const [username, setUsername] = useState('admin')
  const [password, setPassword] = useState('')
  const [confirm, setConfirm] = useState('')
  const [lanTrust, setLanTrust] = useState(false)
  const [setupToken, setSetupToken] = useState('')
  const rt = data?.runtime

  const create = useMutation({
    mutationFn: () => api.post('/setup', { username, password, lan_trust: lanTrust, setup_token: setupToken }),
    onSuccess: () => refresh(),
  })
  const mismatch = confirm !== '' && confirm !== password
  const tooShort = password !== '' && password.length < MIN_PASSWORD
  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (!mismatch && !tooShort) create.mutate()
  }

  return (
    <div className="flex min-h-full items-center justify-center p-4">
      <Card className="anim-rise w-full max-w-md p-7">
        <Logo size="lg" />
        <PageTitle title="Set up" />
        <h1 className="mt-6 text-xl font-semibold tracking-tight">Welcome. Let's set up your admin account.</h1>
        <p className="mt-1 text-sm text-muted">This account can change every setting. You can add more people afterwards.</p>

        <form onSubmit={submit} className="mt-6 space-y-4">
          <Field label="Username">
            <Input data-autofocus autoFocus value={username} onChange={(e) => setUsername(e.target.value)} autoComplete="username" required />
          </Field>
          <Field label="Password" error={tooShort ? PASSWORD_TOO_SHORT : null} hint={PASSWORD_HINT}>
            <Input type="password" value={password} onChange={(e) => setPassword(e.target.value)} autoComplete="new-password" required />
          </Field>
          <Field label="Confirm password" error={mismatch ? 'The passwords do not match.' : null}>
            <Input type="password" value={confirm} onChange={(e) => setConfirm(e.target.value)} autoComplete="new-password" required />
          </Field>

          <div className="rounded-2xl border border-line p-4">
            <Toggle label="Trust my home network" description="Skip sign-in from this LAN. Anywhere else still needs the password." checked={lanTrust} onChange={setLanTrust} />
            {lanTrust && (
              <div className="mt-3">
                <Note tone="warn">Everyone on your network gets admin access without signing in. Leave this off on shared or guest networks.</Note>
              </div>
            )}
          </div>

          <Advanced>
            <Field
              label="Setup token"
              hint={
                rt?.in_container
                  ? 'Only needed when setting up from outside your network. It is the MARROW_SETUP_TOKEN value in your container environment.'
                  : 'Only needed when setting up from outside your network. It is the MARROW_SETUP_TOKEN value in the service environment.'
              }
            >
              <Input value={setupToken} onChange={(e) => setSetupToken(e.target.value)} autoComplete="off" />
            </Field>
          </Advanced>

          <ErrorNote>{create.error ? errorMessage(create.error) : null}</ErrorNote>
          <Button type="submit" variant="primary" size="lg" className="w-full" loading={create.isPending} icon={<ArrowRight />} iconPosition="end" disabled={!username || !password || !confirm || mismatch || tooShort}>
            Create account
          </Button>
        </form>
        <p className="mt-5 flex items-center gap-2 text-[12.5px] text-muted">
          <ShieldCheck className="size-4 shrink-0" />
          Locked out later? Run <code className="font-mono">marrowctl auth reset</code> on the host.
        </p>
      </Card>
    </div>
  )
}
