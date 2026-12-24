import { useMutation } from '@tanstack/react-query'
import { LogOut, Menu, Monitor, Moon, Sun } from 'lucide-react'
import { useLayoutEffect, useRef, useState } from 'react'
import { NavLink, Outlet, useLocation, useNavigationType } from 'react-router'

import mark from '@/assets/marrow-mark.png'
import { api } from '@/lib/api'
import { useLive } from '@/lib/live'
import { useMe, useRefreshStatus } from '@/lib/session'
import { useTheme, type ThemeMode } from '@/lib/theme'
import { nav, type NavItem } from '@/routes'
import { DownloadCount } from '@/shell/DownloadCount'
import { SideSearch } from '@/shell/SideSearch'
import { Badge, Card, IconButton, cx } from '@/ui/kit'
import { Drawer } from '@/ui/overlay'

export function Logo({ size = 'md' }: { size?: 'md' | 'lg' }) {
  return (
    <span className="inline-flex items-center gap-2.5">
      <img src={mark} alt="" className={size === 'lg' ? 'h-14 w-auto' : 'h-8 w-auto'} />
      <span className={cx('font-semibold tracking-[0.18em] uppercase', size === 'lg' ? 'text-2xl' : 'text-[15px]')}>Marrow</span>
    </span>
  )
}

const groups: { id: NavItem['group']; label: string }[] = [
  { id: 'main', label: '' },
  { id: 'manage', label: 'Manage' },
  { id: 'system', label: 'System' },
]

function NavList({ onNavigate }: { onNavigate?: () => void }) {
  const { can } = useMe()
  return (
    <nav aria-label="Main" className="flex flex-col gap-4">
      {groups.map((g) => {
        const items = nav.filter((n) => n.group === g.id && (!n.min || can(n.min)))
        if (items.length === 0) return null
        return (
          <div key={g.id}>
            {g.label && <p className="mb-1 px-3 text-[11px] font-semibold tracking-[0.08em] text-muted uppercase">{g.label}</p>}
            <ul className="flex flex-col gap-0.5">
              {items.map((item) => (
                <li key={item.to}>
                  {item.soon ? (
                    <NavLink to={item.to} onClick={onNavigate} className="flex h-10 items-center gap-3 rounded-xl px-3 text-sm font-medium text-muted/70 hover:bg-ink/5">
                      <item.icon className="size-[18px]" />
                      {item.label}
                      <Badge className="ml-auto">Soon</Badge>
                    </NavLink>
                  ) : (
                    <NavLink
                      to={item.to}
                      end={item.to === '/'}
                      onClick={onNavigate}
                      className={({ isActive }) =>
                        cx('flex h-10 items-center gap-3 rounded-xl px-3 text-sm font-medium transition-colors', isActive ? 'bg-accent/14 text-accent' : 'text-ink/80 hover:bg-ink/6 hover:text-ink')
                      }
                    >
                      <item.icon className="size-[18px]" />
                      {item.label}
                      {item.to === '/activity' && <DownloadCount />}
                    </NavLink>
                  )}
                </li>
              ))}
            </ul>
          </div>
        )
      })}
    </nav>
  )
}

const themeCycle: ThemeMode[] = ['auto', 'light', 'dark']
const themeIcon = { auto: Monitor, light: Sun, dark: Moon }
const themeName = { auto: 'Auto', light: 'Light', dark: 'Dark' }

function UserBar() {
  const { account, via } = useMe()
  const { mode, setMode } = useTheme()
  const refresh = useRefreshStatus()
  const next = themeCycle[(themeCycle.indexOf(mode) + 1) % themeCycle.length]
  const Icon = themeIcon[mode]
  const saveTheme = useMutation({ mutationFn: (m: ThemeMode) => api.patch('/me', { theme_mode: m }) })
  const logout = useMutation({ mutationFn: () => api.post('/auth/logout'), onSettled: () => refresh() })
  return (
    <div className="flex items-center gap-1 border-t border-line pt-3">
      <div className="min-w-0 flex-1 px-2">
        <p className="truncate text-[13px] font-semibold">{account?.display_name || account?.username}</p>
        <p className="truncate text-[11.5px] text-muted capitalize">
          {account?.role}
          {via === 'lan' && ' · LAN trust'}
          {via === 'proxy' && ' · via proxy'}
        </p>
      </div>
      <IconButton
        label={`Theme: ${themeName[mode]}. Switch to ${themeName[next]}`}
        onClick={() => {
          setMode(next)
          saveTheme.mutate(next)
        }}
      >
        <Icon />
      </IconButton>
      {via === 'session' && (
        <IconButton label="Sign out" onClick={() => logout.mutate()}>
          <LogOut />
        </IconButton>
      )}
    </div>
  )
}

export function Shell() {
  const [menuOpen, setMenuOpen] = useState(false)
  const location = useLocation()
  const navType = useNavigationType()
  const mainRef = useRef<HTMLElement>(null)
  // A new page starts at its top. Back and forward keep where the browser left them.
  useLayoutEffect(() => {
    if (navType === 'POP') return
    mainRef.current?.scrollTo(0, 0)
    window.scrollTo(0, 0)
  }, [location.pathname, navType])
  useLive()
  // Embedded service tabs get the whole viewport with no glass stacked on top.
  const immersive = location.pathname.startsWith('/portal/tab/') || location.pathname.startsWith('/play/')
  return (
    <div className="flex h-full">
      <aside className="hidden w-64 shrink-0 p-3 lg:block">
        <Card className="flex h-full flex-col gap-5 p-3">
          <div className="px-2 pt-2">
            <Logo />
          </div>
          <div className="-m-1 flex min-h-0 flex-1 flex-col gap-4 overflow-y-auto p-1">
            <SideSearch />
            <NavList />
          </div>
          <UserBar />
        </Card>
      </aside>

      <div className="flex min-w-0 flex-1 flex-col">
        <div className="flex items-center justify-between px-4 pt-3 lg:hidden">
          <Logo />
          <IconButton label="Open menu" onClick={() => setMenuOpen(true)}>
            <Menu />
          </IconButton>
        </div>
        <main id="main" ref={mainRef} className={cx('min-h-0 flex-1 overflow-y-auto', immersive ? 'p-3 lg:pl-0' : 'px-4 py-6 lg:px-8 lg:py-8')}>
          <div className={immersive ? 'h-full' : 'mx-auto max-w-7xl'}>
            <Outlet />
          </div>
        </main>
      </div>

      <Drawer open={menuOpen} onClose={() => setMenuOpen(false)} title="Menu">
        <div className="flex flex-col gap-5">
          <SideSearch onNavigate={() => setMenuOpen(false)} />
          <NavList onNavigate={() => setMenuOpen(false)} />
          <UserBar />
        </div>
      </Drawer>
    </div>
  )
}
