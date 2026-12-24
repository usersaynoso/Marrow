import { Activity as ActivityIcon, CalendarDays, Clapperboard, ListX, Compass, Home as HomeIcon, Inbox, Settings, Tv, type LucideIcon } from 'lucide-react'
import { lazy, Suspense, type ReactNode } from 'react'

import './features/search'
import './features/files'
import './features/watch'
import './features/watched'

import type { Role } from './lib/api'
import { Activity } from './pages/Activity'
import { Calendar } from './pages/Calendar'
import { Discover } from './pages/Discover'
import { Home } from './pages/Home'
import { Item } from './pages/Item'
import { Library } from './pages/Library'
import { PortalTab } from './pages/PortalTab'
import { Requests } from './pages/Requests'
import { WantedPage } from './pages/Wanted'
import { SettingsPage } from './pages/settings/SettingsPage'

// The player brings hls.js with it, so it is loaded only when needed.
const Player = lazy(() => import('./pages/Player').then((m) => ({ default: m.Player })))
const Watch = lazy(() => import('./pages/Watch').then((m) => ({ default: m.Watch })))

export type RouteDef = { path: string; element: ReactNode }

export type NavItem = {
  to: string
  label: string
  icon: LucideIcon
  min?: Role
  /** Shown greyed out with a "Soon" tag. */
  soon?: boolean
  group: 'main' | 'manage' | 'system'
}

export const routes: RouteDef[] = [
  { path: '/', element: <Home /> },
  { path: '/movies', element: <Library key="movie" type="movie" /> },
  { path: '/tv', element: <Library key="tv" type="tv" /> },
  { path: '/library/:id', element: <Item /> },
  { path: '/discover', element: <Discover /> },
  { path: '/requests', element: <Requests /> },
  { path: '/activity', element: <Activity /> },
  { path: '/calendar', element: <Calendar /> },
  { path: '/wanted', element: <WantedPage /> },
  { path: '/play/:id', element: (
      <Suspense fallback={null}>
        <Player />
      </Suspense>
    ),
  },
  { path: '/watch/:id', element: (
      <Suspense fallback={null}>
        <Watch />
      </Suspense>
    ),
  },
  { path: '/portal/tab/:id', element: <PortalTab /> },
  { path: '/settings', element: <SettingsPage /> },
  { path: '/settings/:section', element: <SettingsPage /> },
]

export const nav: NavItem[] = [
  { to: '/', label: 'Home', icon: HomeIcon, group: 'main' },
  { to: '/movies', label: 'Films', icon: Clapperboard, group: 'main' },
  { to: '/tv', label: 'Series', icon: Tv, group: 'main' },
  { to: '/calendar', label: 'Calendar', icon: CalendarDays, group: 'main' },
  { to: '/discover', label: 'Discover', icon: Compass, group: 'main', min: 'requester' },
  { to: '/requests', label: 'Requests', icon: Inbox, group: 'main', min: 'requester' },
  { to: '/activity', label: 'Activity', icon: ActivityIcon, group: 'manage', min: 'editor' },
  { to: '/wanted', label: 'Wanted', icon: ListX, group: 'manage', min: 'editor' },
  { to: '/settings', label: 'Settings', icon: Settings, group: 'system' },
]
