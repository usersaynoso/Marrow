import { useMutation } from '@tanstack/react-query'
import { KeyRound } from 'lucide-react'
import { useState, type FormEvent } from 'react'
import { useSearchParams } from 'react-router'

import { api, errorMessage } from '@/lib/api'
import { useRefreshStatus, useStatus } from '@/lib/session'
import { Logo } from '@/shell/Shell'
import { Button, Card, ErrorNote, Field, Input } from '@/ui/kit'
import { PageTitle } from '@/ui/title'

export function Login() {
  const { data } = useStatus()
  const refresh = useRefreshStatus()
  const [params] = useSearchParams()
  const [username, setUsername] = useState('')
  const [password, setPassword] = useState('')
  const [code, setCode] = useState('')
  const [needTotp, setNeedTotp] = useState(false)

  const login = useMutation({
    mutationFn: () => api.post<{ totp_required?: boolean }>('/auth/login', { username, password }),
    onSuccess: (res) => (res.totp_required ? setNeedTotp(true) : refresh()),
  })
  const totp = useMutation({ mutationFn: () => api.post('/auth/totp', { code }), onSuccess: () => refresh() })
  const error = login.error ?? totp.error
  const ssoError = params.get('error')

  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (needTotp) totp.mutate()
    else login.mutate()
  }

  return (
    <div className="flex min-h-full items-center justify-center p-4">
      <Card className="anim-rise w-full max-w-sm p-7">
        <Logo size="lg" />
        <PageTitle title="Sign in" />
        <h1 className="mt-6 text-xl font-semibold tracking-tight">{needTotp ? 'Two-factor code' : 'Sign in'}</h1>
        <form onSubmit={submit} className="mt-5 space-y-4">
          {needTotp ? (
            <Field label="Six-digit code" hint="From your authenticator app.">
              <Input data-autofocus autoFocus inputMode="numeric" autoComplete="one-time-code" pattern="[0-9 ]*" maxLength={7} value={code} onChange={(e) => setCode(e.target.value)} required />
            </Field>
          ) : (
            <>
              <Field label="Username">
                <Input autoFocus value={username} onChange={(e) => setUsername(e.target.value)} autoComplete="username" required />
              </Field>
              <Field label="Password">
                <Input type="password" value={password} onChange={(e) => setPassword(e.target.value)} autoComplete="current-password" required />
              </Field>
            </>
          )}
          <ErrorNote>{error ? errorMessage(error) : ssoError}</ErrorNote>
          <Button type="submit" variant="primary" size="lg" className="w-full" loading={login.isPending || totp.isPending}>
            {needTotp ? 'Verify' : 'Sign in'}
          </Button>
          {needTotp && (
            <Button
              variant="quiet"
              className="w-full"
              onClick={() => {
                setNeedTotp(false)
                setCode('')
                totp.reset()
              }}
            >
              Back
            </Button>
          )}
        </form>
        {!needTotp && data?.auth.oidc_enabled && (
          <a href="/api/v1/auth/oidc/start" className="mt-3 flex h-12 w-full items-center justify-center gap-2 rounded-full border border-line text-[15px] font-medium hover:bg-ink/5">
            <KeyRound className="size-[18px]" />
            {data.auth.oidc_label || 'Sign in with SSO'}
          </a>
        )}
      </Card>
    </div>
  )
}
