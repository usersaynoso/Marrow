import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { Check, Clock, Search, Settings } from 'lucide-react'
import { useEffect, useState } from 'react'
import { useSearchParams } from 'react-router'

import { ApiError, api, errorMessage } from '@/lib/api'
import { useMe } from '@/lib/session'
import type { Discovered } from '@/lib/types'
import { Badge, Button, Empty, ErrorNote, Input, PageHeader, Section, Spinner, Tabs } from '@/ui/kit'
import { AddDrawer, PosterCard, PosterGrid, StatusBadge } from '@/ui/media'

type Kind = 'all' | 'movie' | 'tv'

function useDebounced<T>(value: T, ms: number): T {
  const [v, setV] = useState(value)
  useEffect(() => {
    const t = setTimeout(() => setV(value), ms)
    return () => clearTimeout(t)
  }, [value, ms])
  return v
}

export function Results({ items, onPick }: { items: Discovered[]; onPick: (d: Discovered) => void }) {
  return (
    <PosterGrid>
      {items.map((d) => {
        const badge = d.library_id ? (
          <StatusBadge status={d.library_status ?? 'wanted'} />
        ) : d.request_status === 'pending' ? (
          <Badge tone="warn">
            <Clock /> Requested
          </Badge>
        ) : d.request_status === 'approved' ? (
          <Badge tone="accent">
            <Check /> Approved
          </Badge>
        ) : d.excluded ? (
          <Badge>Excluded</Badge>
        ) : null
        const subtitle = `${d.year || 'TBA'} · ${d.media_type === 'tv' ? 'Series' : 'Film'}`
        return d.library_id ? (
          <PosterCard key={`${d.media_type}-${d.tmdb_id}`} to={`/library/${d.library_id}`} src={d.poster_url} title={d.title} type={d.media_type} subtitle={subtitle} badge={badge} />
        ) : (
          <PosterCard key={`${d.media_type}-${d.tmdb_id}`} onClick={() => onPick(d)} src={d.poster_url} title={d.title} type={d.media_type} subtitle={subtitle} badge={badge} />
        )
      })}
    </PosterGrid>
  )
}

export function Discover() {
  const { can } = useMe()
  const [params, setParams] = useSearchParams()
  const initial = params.get('type')
  const [kind, setKind] = useState<Kind>(initial === 'movie' || initial === 'tv' ? initial : 'all')
  const [text, setText] = useState(params.get('q') ?? '')
  const term = useDebounced(text.trim(), 350)
  const [target, setTarget] = useState<Discovered | null>(null)
  const typeParam = kind === 'all' ? '' : kind

  useEffect(() => {
    const next = new URLSearchParams()
    if (term) next.set('q', term)
    if (kind !== 'all') next.set('type', kind)
    setParams(next, { replace: true })
  }, [term, kind, setParams])

  const search = useQuery({
    queryKey: ['discover', 'search', typeParam, term],
    queryFn: () => api.get<Discovered[]>(`/metadata/search?q=${encodeURIComponent(term)}&type=${typeParam}`),
    enabled: term.length >= 2,
    placeholderData: keepPreviousData,
    retry: false,
  })
  const browseType = kind === 'tv' ? 'tv' : 'movie'
  const trending = useQuery({ queryKey: ['discover', 'trending', browseType], queryFn: () => api.get<Discovered[]>(`/metadata/browse?type=${browseType}&list=trending`), enabled: term.length < 2, retry: false })
  const upcoming = useQuery({ queryKey: ['discover', 'upcoming', browseType], queryFn: () => api.get<Discovered[]>(`/metadata/browse?type=${browseType}&list=upcoming`), enabled: term.length < 2 && !trending.error, retry: false })

  const err = search.error ?? trending.error
  const needsKey = err instanceof ApiError && err.status === 412

  return (
    <div>
      <PageHeader title="Discover" subtitle={can('editor') ? 'Find a film or series and add it to the library.' : 'Find a film or series and ask for it.'} />
      <div className="mb-6 flex flex-wrap items-center gap-3">
        <div className="relative min-w-60 flex-1">
          <Search className="pointer-events-none absolute top-1/2 left-3.5 size-[18px] -translate-y-1/2 text-muted" />
          <Input autoFocus aria-label="Search for a film or series" placeholder="Search by title, or paste an IMDb id" value={text} onChange={(e) => setText(e.target.value)} className="h-12 pl-11 text-[15px]" />
        </div>
        <Tabs
          label="Type"
          value={kind}
          onChange={setKind}
          options={[
            { value: 'all', label: 'All' },
            { value: 'movie', label: 'Films' },
            { value: 'tv', label: 'Series' },
          ]}
        />
      </div>

      {needsKey ? (
        <Empty
          icon={<Settings />}
          title="Add a TMDB key to search"
          action={
            can('admin') && (
              <Button variant="primary" to="/settings/metadata">
                Open metadata settings
              </Button>
            )
          }
        >
          Marrow looks titles up with your own free TMDB API key. {can('admin') ? 'It takes a minute to set up.' : 'Ask an admin to add one.'}
        </Empty>
      ) : err ? (
        <ErrorNote>{errorMessage(err)}</ErrorNote>
      ) : term.length >= 2 ? (
        search.isLoading ? (
          <div className="flex justify-center p-16">
            <Spinner className="size-7" />
          </div>
        ) : !search.data?.length ? (
          <Empty title="No matches">Check the spelling, or try the original title.</Empty>
        ) : (
          <Results items={search.data} onPick={setTarget} />
        )
      ) : trending.isLoading ? (
        <div className="flex justify-center p-16">
          <Spinner className="size-7" />
        </div>
      ) : (
        <>
          {!!trending.data?.length && (
            <Section title={`Trending ${browseType === 'tv' ? 'series' : 'films'} this week`}>
              <Results items={trending.data.slice(0, 14)} onPick={setTarget} />
            </Section>
          )}
          {!!upcoming.data?.length && (
            <Section title={browseType === 'tv' ? 'On the air' : 'Coming soon'}>
              <Results items={upcoming.data.slice(0, 14)} onPick={setTarget} />
            </Section>
          )}
        </>
      )}
      <AddDrawer target={target} onClose={() => setTarget(null)} />
    </div>
  )
}
