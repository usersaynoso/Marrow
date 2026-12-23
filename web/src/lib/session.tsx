import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useEffect } from 'react'

import { api, atLeast, type Role, type Status } from './api'
import { useTheme } from './theme'

export const statusKey = ['status'] as const

/** The bootstrap call: setup state, auth modes, runtime and the signed-in user. */
export function useStatus() {
  return useQuery({ queryKey: statusKey, queryFn: ({ signal }) => api.get<Status>('/status', signal), staleTime: 30_000 })
}

export function useMe() {
  const { data } = useStatus()
  const user = data?.user ?? null
  return {
    account: user?.account ?? null,
    role: user?.role,
    via: user?.via,
    can: (min: Role) => atLeast(user?.role, min),
  }
}

export function useRuntime() {
  return useStatus().data?.runtime
}

/** Refetches status, e.g. after signing in or out. */
export function useRefreshStatus() {
  const qc = useQueryClient()
  return () => qc.invalidateQueries({ queryKey: statusKey })
}

/**
 * Keeps appearance in step with the account: the stored preference wins when
 * you sign in on a new browser, and it is mirrored to localStorage so the
 * anti-flash script can apply it before the app loads.
 */
export function useAccountAppearance() {
  const { account } = useMe()
  const { setMode, setReducedGlass } = useTheme()
  const id = account?.id
  const themeMode = account?.theme_mode
  const reduced = account?.reduced_glass
  useEffect(() => {
    if (id === undefined || themeMode === undefined || reduced === undefined) return
    setMode(themeMode)
    setReducedGlass(reduced)
  }, [id, themeMode, reduced, setMode, setReducedGlass])
}
