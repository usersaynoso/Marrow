import { keepPreviousData, useInfiniteQuery, useQuery } from '@tanstack/react-query'
import { Check, Clock, PartyPopper, Search, Settings, Star } from 'lucide-react'
import { useState } from 'react'

import { ApiError, api, errorMessage } from '@/lib/api'
import { useRememberedSwitch, useUrlChoices, useUrlText } from '@/lib/page-state'
import { useMe } from '@/lib/session'
import type { Discovered } from '@/lib/types'
import { Badge, Button, Empty, ErrorNote, Input, PageHeader, Pill, Section, Select, Spinner, Tabs, Toggle } from '@/ui/kit'
import { AddDrawer, PosterCard, PosterGrid, PosterStatus } from '@/ui/media'

type Kind = 'all' | 'movie' | 'tv'
type BrowsePage = { results: Discovered[]; page: number; total_pages: number }
type Genre = { id: number; name: string }

const lists = [
  { id: 'trending', label: 'Trending' },
  { id: 'popular', label: 'Popular' },
  { id: 'top_rated', label: 'Top rated' },
  { id: 'upcoming', label: 'Coming soon' },
] as const

export function Results({ items, onPick }: { items: Discovered[]; onPick: (d: Discovered) => void }) {
  return (
    <PosterGrid>
      {items.map((d) => {
        const badge = d.library_id ? (
          <PosterStatus status={d.library_status ?? 'wanted'} monitored={d.library_monitored ?? true} ended={!!d.library_ended} />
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
        const subtitle = (
          <>
            {d.year || 'TBA'} · {d.media_type === 'tv' ? 'Series' : 'Film'}
            {d.rating > 0 && (
              <>
                {' · '}
                <Star className="mb-0.5 inline size-3 fill-current" aria-hidden />
                <span className="sr-only">rated </span> {d.rating.toFixed(1)}
              </>
            )}
          </>
        )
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
  const [params, choose] = useUrlChoices()
  // Everything chosen lives in the address, so Back returns to the same results.
  const asked = params.get('type')
  const kind: Kind = asked === 'movie' || asked === 'tv' ? asked : 'all'
  const term = params.get('q') ?? ''
  const genre = Number(params.get('genre')) || 0
  const list = genre ? 'genre' : (lists.find((l) => l.id === params.get('list'))?.id ?? 'trending')
  const [text, setText] = useUrlText(term, (q) => choose({ q }))
  const [target, setTarget] = useState<Discovered | null>(null)
  // What is already here is left out of the lists to browse, never out of a search.
  const [showMine, setShowMine] = useRememberedSwitch('marrow.discover.showMine', false)
  const searching = term.length >= 2
  const typeParam = kind === 'all' ? '' : kind

  const search = useQuery({
    queryKey: ['discover', 'search', typeParam, term],
    queryFn: () => api.get<Discovered[]>(`/metadata/search?q=${encodeURIComponent(term)}&type=${typeParam}`),
    enabled: searching,
    placeholderData: keepPreviousData,
    retry: false,
  })
  const browseType = kind === 'tv' ? 'tv' : 'movie'
  const browse = useInfiniteQuery({
    queryKey: ['discover', 'browse', browseType, list, genre, showMine],
    queryFn: ({ pageParam }) => api.get<BrowsePage>(`/metadata/browse?type=${browseType}&list=${list}${genre ? `&genre=${genre}` : ''}${showMine ? '' : '&hide_known=1'}&page=${pageParam}`),
    initialPageParam: 1,
    getNextPageParam: (last) => (last.page < last.total_pages ? last.page + 1 : undefined),
    enabled: !searching,
    retry: false,
  })
  const genres = useQuery({ queryKey: ['genres', browseType], queryFn: () => api.get<Genre[]>(`/metadata/genres?type=${browseType}`), enabled: !searching && !!browse.data, staleTime: Infinity, retry: false })

  // The lists shift between pages, so a title can come round twice.
  const seen = new Set<number>()
  const found = (browse.data?.pages ?? []).flatMap((p) => p.results).filter((d) => !seen.has(d.tmdb_id) && !!seen.add(d.tmdb_id))

  const err = searching ? search.error : browse.data ? null : browse.error
  const needsKey = err instanceof ApiError && err.status === 412
  const noun = browseType === 'tv' ? 'series' : 'films'
  const heading = {
    trending: `Trending ${noun} this week`,
    popular: `Popular ${noun}`,
    top_rated: `Top rated ${noun}`,
    upcoming: browseType === 'tv' ? 'On the air' : 'Coming soon',
    genre: `${genres.data?.find((g) => g.id === genre)?.name ?? 'Genre'} ${noun}`,
  }[list]
  const loading = (
    <div className="flex justify-center p-16">
      <Spinner className="size-7" />
    </div>
  )

  return (
    <div>
      <PageHeader title="Discover" subtitle={can('editor') ? 'Find a film or series and add it to the library.' : 'Find a film or series and ask for it.'} />
      <div className="mb-5 flex flex-wrap items-center gap-3">
        <div className="relative min-w-60 flex-1">
          <Search className="pointer-events-none absolute top-1/2 left-3.5 size-[18px] -translate-y-1/2 text-muted" />
          <Input autoFocus aria-label="Search for a film or series" placeholder="Search by title, or paste an IMDb id" value={text} onChange={(e) => setText(e.target.value)} className="h-12 pl-11 text-[15px]" />
        </div>
        <Tabs
          label="Type"
          value={kind}
          // Films and series have different genres, so a chosen one is dropped.
          onChange={(v) => choose({ type: v === 'all' ? '' : v, genre: '' })}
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
      ) : searching ? (
        err ? (
          <ErrorNote>{errorMessage(err)}</ErrorNote>
        ) : search.isLoading ? (
          loading
        ) : !search.data?.length ? (
          <Empty title="No matches">Check the spelling, or try the original title.</Empty>
        ) : (
          <Results items={search.data} onPick={setTarget} />
        )
      ) : (
        <>
          <div className="mb-6 flex flex-wrap items-center gap-x-4 gap-y-3">
            <div role="group" aria-label="Browse" className="flex flex-wrap items-center gap-2">
              {lists.map((l) => (
                <Pill key={l.id} active={list === l.id} onClick={() => choose({ list: l.id === 'trending' ? '' : l.id, genre: '' })}>
                  {l.id === 'upcoming' && browseType === 'tv' ? 'On the air' : l.label}
                </Pill>
              ))}
              {!!genres.data?.length && (
                <Select aria-label="Genre" value={genre || ''} onChange={(e) => choose({ genre: e.target.value, list: '' })} className="h-8! w-40! py-0 text-[13px]">
                  <option value="">Any genre</option>
                  {genres.data.map((g) => (
                    <option key={g.id} value={g.id}>
                      {g.name}
                    </option>
                  ))}
                </Select>
              )}
            </div>
            <div className="sm:ml-auto">
              <Toggle label="Show what I already have" checked={showMine} onChange={setShowMine} />
            </div>
          </div>
          {err ? (
            <ErrorNote>{errorMessage(err)}</ErrorNote>
          ) : browse.isLoading ? (
            loading
          ) : (
            <Section title={heading}>
              {found.length > 0 ? (
                <Results items={found} onPick={setTarget} />
              ) : showMine ? (
                <Empty title="Nothing to show">Try another list.</Empty>
              ) : (
                <Empty icon={<PartyPopper />} title="Nothing new here">
                  {browse.hasNextPage ? 'You already have everything so far on this list. There may be more further down.' : 'You already have everything on this list.'}
                </Empty>
              )}
              {browse.hasNextPage && (
                <div className="mt-8 flex flex-col items-center gap-2">
                  <Button loading={browse.isFetchingNextPage} onClick={() => void browse.fetchNextPage()}>
                    Load more
                  </Button>
                  {browse.isFetchNextPageError && <ErrorNote>{errorMessage(browse.error)}</ErrorNote>}
                </div>
              )}
            </Section>
          )}
        </>
      )}
      <AddDrawer target={target} onClose={() => setTarget(null)} />
    </div>
  )
}
