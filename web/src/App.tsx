import { useEffect } from 'react'
import { Navigate, Route, Routes, useLocation } from 'react-router'

import { useAccountAppearance, useRefreshStatus, useStatus } from './lib/session'
import { Login } from './pages/Login'
import { Setup } from './pages/Setup'
import { routes } from './routes'
import { Shell } from './shell/Shell'
import { Button, Empty, Spinner } from './ui/kit'
import { PageTitle } from './ui/title'

export function App() {
  const { data, isLoading, error, refetch } = useStatus()
  const refresh = useRefreshStatus()
  const location = useLocation()
  useAccountAppearance()

  // Any 401 from the API means the session ended: re-read status, which
  // sends the user to the sign-in page.
  useEffect(() => {
    const on = () => void refresh()
    window.addEventListener('marrow:unauthorised', on)
    return () => window.removeEventListener('marrow:unauthorised', on)
  })

  if (isLoading) {
    return (
      <div className="flex h-full items-center justify-center">
        <Spinner className="size-7" />
      </div>
    )
  }
  if (error || !data) {
    return (
      <div className="flex h-full items-center justify-center">
        <Empty title="Marrow is not responding" action={<Button onClick={() => void refetch()}>Try again</Button>}>
          The interface loaded but the server did not answer. Check that the Marrow service is running.
        </Empty>
      </div>
    )
  }
  if (data.setup_required) {
    return (
      <Routes>
        <Route path="/setup" element={<Setup />} />
        <Route path="*" element={<Navigate to="/setup" replace />} />
      </Routes>
    )
  }
  if (!data.user) {
    return (
      <Routes>
        <Route path="/login" element={<Login />} />
        <Route path="*" element={<Navigate to="/login" replace state={{ from: location.pathname }} />} />
      </Routes>
    )
  }
  return (
    <Routes>
      <Route element={<Shell />}>
        {routes.map((r) => (
          <Route key={r.path} path={r.path} element={r.element} />
        ))}
        <Route path="/login" element={<Navigate to="/" replace />} />
        <Route path="/setup" element={<Navigate to="/" replace />} />
        <Route path="*" element={<><PageTitle title="Page not found" /><Empty title="Page not found">That address does not match anything in Marrow.</Empty></>} />
      </Route>
    </Routes>
  )
}
