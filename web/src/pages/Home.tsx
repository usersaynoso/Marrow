import { useQuery, useQueryClient } from '@tanstack/react-query'
import { AppWindow, ExternalLink, LayoutGrid, RefreshCw, Search } from 'lucide-react'
import { useEffect, useState, type ReactNode } from 'react'
import { Link, useNavigate } from 'react-router'

import { api } from '@/lib/api'
import { useMe } from '@/lib/session'
import type { Discovered, LibraryRow, MediaRequest, Tile } from '@/lib/types'
import { Badge, Button, Card, Empty, IconButton, Input, PageHeader, Panel, Section, Spinner, cx } from '@/ui/kit'
import { AddDrawer, PosterCard, StatusBadge } from '@/ui/media'

import { Results } from './Discover'

/** Extra dashboard blocks added by later features (queue, calendar). */
export const homeBlocks: (() => ReactNode)[] = []

type Found = { library: LibraryRow[]; tiles: Tile[]; discover: Discovered[] }

function TileIcon({ tile }: { tile: Tile }) {
  const [broken, setBroken] = useState(false)
  if (tile.icon && !broken && /^(https?:\/\/|\/|data:image\/)/.test(tile.icon)) {
    return <img src={tile.icon} alt="" onError={() => setBroken(true)} className="size-10 rounded-xl object-contain" />
  }
  // A short text or emoji icon, or the title's initial.
  return <span className="flex size-10 items-center justify-center rounded-xl bg-accent/14 text-lg font-semibold text-accent">{tile.icon && tile.icon.length <= 3 ? tile.icon : tile.title.slice(0, 1).toUpperCase()}</span>
}

export function TileCard({ tile }: { tile: Tile }) {
  const dot = tile.health_status === 'up' ? 'bg-good' : tile.health_status === 'down' ? 'bg-bad' : 'bg-muted/50'
  const label = tile.health_status === 'up' ? `Up, ${tile.health_latency_ms} ms` : tile.health_status === 'down' ? 'Not responding' : 'Not checked yet'
  const inner = (
    <Card live className="flex h-full items-center gap-3.5 p-4 transition-transform group-hover:-translate-y-0.5">
      <TileIcon tile={tile} />
      <div className="min-w-0 flex-1">
        <p className="truncate text-sm font-semibold">{tile.title}</p>
        <p className="flex items-center gap-1.5 truncate text-xs text-muted">
          <span className={cx('size-2 shrink-0 rounded-full', dot)} aria-hidden />
          {label}
        </p>
      </div>
      {tile.embed ? <AppWindow className="size-4 shrink-0 text-muted" /> : <ExternalLink className="size-4 shrink-0 text-muted" />}
    </Card>
  )
  const cls = 'group block rounded-3xl focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent'
  return tile.embed ? (
    <Link to={`/portal/tab/${tile.id}`} className={cls}>
      {inner}
    </Link>
  ) : (
    <a href={tile.url} target="_blank" rel="noreferrer noopener" className={cls}>
      {inner}
    </a>
  )
}

function useDebounced<T>(value: T, ms: number): T {
  const [v, setV] = useState(value)
  useEffect(() => {
    const t = setTimeout(() => setV(value), ms)
    return () => clearTimeout(t)
  }, [value, ms])
  return v
}

export function Home() {
  const { can, account } = useMe()
  const qc = useQueryClient()
  const navigate = useNavigate()
  const [text, setText] = useState('')
  const term = useDebounced(text.trim(), 300)
  const [target, setTarget] = useState<Discovered | null>(null)
  // Services are an extra: hidden until an admin switches them on in Settings.
  const portal = useQuery({ queryKey: ['portal-settings'], queryFn: () => api.get<{ enabled: boolean }>('/portal/settings') })
  const services = portal.data?.enabled === true
  const tiles = useQuery({ queryKey: ['portal'], queryFn: () => api.get<Tile[]>('/portal'), enabled: services })
  const recent = useQuery({ queryKey: ['library', 'recent'], queryFn: () => api.get<LibraryRow[]>('/library?sort=added') })
  const requests = useQuery({ queryKey: ['requests'], queryFn: () => api.get<MediaRequest[]>('/requests'), enabled: can('editor') })
  const found = useQuery({ queryKey: ['search', term], queryFn: () => api.get<Found>(`/search?q=${encodeURIComponent(term)}`), enabled: term.length >= 2 })
  const pending = requests.data?.filter((r) => r.status === 'pending').length ?? 0
  const byCategory = new Map<string, Tile[]>()
  for (const t of tiles.data ?? []) byCategory.set(t.category, [...(byCategory.get(t.category) ?? []), t])
  const hour = new Date().getHours()
  const greeting = hour < 12 ? 'Good morning' : hour < 18 ? 'Good afternoon' : 'Good evening'
  const rows = recent.data ?? []
  const counts = { movie: rows.filter((r) => r.media_type === 'movie').length, tv: rows.filter((r) => r.media_type === 'tv').length, wanted: rows.filter((r) => r.status === 'wanted' || r.status === 'partial').length }

  return (
    <div>
      <PageHeader title={`${greeting}, ${account?.display_name || account?.username}`} tab="Home" />
      <form
        role="search"
        className="relative mb-8"
        onSubmit={(e) => {
          e.preventDefault()
          if (term && can('requester')) navigate(`/discover?q=${encodeURIComponent(term)}`)
        }}
      >
        <Search className="pointer-events-none absolute top-1/2 left-4 size-5 -translate-y-1/2 text-muted" />
        <Input aria-label="Search everything" placeholder="Search your library, your services and new titles" value={text} onChange={(e) => setText(e.target.value)} className="h-13 rounded-2xl pl-12 text-[15px]" />
      </form>

      {term.length >= 2 ? (
        found.isLoading ? (
          <div className="flex justify-center p-12">
            <Spinner className="size-7" />
          </div>
        ) : !found.data || found.data.library.length + (services ? found.data.tiles.length : 0) + found.data.discover.length === 0 ? (
          <Empty title="Nothing found">No match in your library, your services or the wider catalogue.</Empty>
        ) : (
          <>
            {services && found.data.tiles.length > 0 && (
              <Section title="Services">
                <div className="grid gap-3 sm:grid-cols-2 xl:grid-cols-4">
                  {found.data.tiles.map((t) => (
                    <TileCard key={t.id} tile={t} />
                  ))}
                </div>
              </Section>
            )}
            {found.data.library.length > 0 && (
              <Section title="In your library">
                <div className="grid grid-cols-[repeat(auto-fill,minmax(8.5rem,1fr))] gap-x-4 gap-y-6">
                  {found.data.library.map((r) => (
                    <PosterCard key={r.id} to={`/library/${r.id}`} src={r.poster_url} title={r.title} type={r.media_type} subtitle={r.year || ''} badge={r.status !== 'available' && <StatusBadge status={r.status} ended={r.series_status === 'ended'} />} />
                  ))}
                </div>
              </Section>
            )}
            {found.data.discover.filter((d) => !d.library_id).length > 0 && (
              <Section title={can('editor') ? 'Add to your library' : 'Request'}>
                <Results items={found.data.discover.filter((d) => !d.library_id)} onPick={setTarget} />
              </Section>
            )}
          </>
        )
      ) : (
        <>
          {pending > 0 && (
            <Link to="/requests" className="mb-6 flex items-center justify-between gap-3 rounded-2xl bg-warn/12 px-4 py-3 text-sm font-medium text-warn hover:bg-warn/18">
              {pending === 1 ? '1 request is waiting for a decision' : `${pending} requests are waiting for a decision`}
              <Badge tone="warn">Review</Badge>
            </Link>
          )}
          {homeBlocks.map((Block, i) => (
            <Block key={i} />
          ))}
          {services && (
            <Section
              title="Services"
              actions={
                (tiles.data?.length ?? 0) > 0 && (
                  <IconButton
                    label="Check services now"
                    onClick={() => void api.post('/portal/check').then(() => qc.invalidateQueries({ queryKey: ['portal'] }))}
                  >
                    <RefreshCw />
                  </IconButton>
                )
              }
            >
              {tiles.isLoading ? (
                <Spinner />
              ) : !tiles.data?.length ? (
                <Panel>
                  <Empty
                    icon={<LayoutGrid />}
                    title="Your services live here"
                    action={
                      can('admin') && (
                        <Button variant="primary" to="/settings/portal">
                          Add a tile
                        </Button>
                      )
                    }
                  >
                    Add tiles for Plex, Jellyfin, your router or anything else with a web page. Each gets a health badge and can open inside Marrow.
                  </Empty>
                </Panel>
              ) : (
                [...byCategory.entries()].map(([cat, list]) => (
                  <div key={cat} className="mb-4">
                    {cat && byCategory.size > 1 && <p className="mb-2 text-xs font-semibold tracking-wide text-muted uppercase">{cat}</p>}
                    <div className="grid gap-3 sm:grid-cols-2 xl:grid-cols-4">
                      {list.map((t) => (
                        <TileCard key={t.id} tile={t} />
                      ))}
                    </div>
                  </div>
                ))
              )}
            </Section>
          )}
          {rows.length > 0 && (
            <Section
              title="Recently added"
              description={`${counts.movie} ${counts.movie === 1 ? 'film' : 'films'} and ${counts.tv} series${counts.wanted > 0 ? `, ${counts.wanted} still wanted` : ''}.`}
            >
              <div className="grid grid-cols-[repeat(auto-fill,minmax(8.5rem,1fr))] gap-x-4 gap-y-6">
                {rows.slice(0, 14).map((r) => (
                  <PosterCard key={r.id} to={`/library/${r.id}`} src={r.poster_url} title={r.title} type={r.media_type} subtitle={r.year || ''} badge={r.status !== 'available' && <StatusBadge status={r.status} ended={r.series_status === 'ended'} />} />
                ))}
              </div>
            </Section>
          )}
        </>
      )}
      <AddDrawer target={target} onClose={() => setTarget(null)} />
    </div>
  )
}
