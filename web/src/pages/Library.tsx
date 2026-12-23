import { useQuery } from '@tanstack/react-query'
import { Clapperboard, ListChecks, Plus, Search, Tv } from 'lucide-react'
import { useMemo, useState } from 'react'

import { api, errorMessage } from '@/lib/api'
import { fmtBytes } from '@/lib/format'
import { useMe } from '@/lib/session'
import type { LibraryRow, MediaType } from '@/lib/types'
import { Button, Empty, ErrorNote, Input, PageHeader, Pill, Select, Spinner } from '@/ui/kit'
import { PosterCard, PosterGrid, PosterStatus } from '@/ui/media'

import { LibraryBulk } from './LibraryBulk'

const filters = [
  { id: '', label: 'All' },
  { id: 'available', label: 'Available' },
  { id: 'wanted', label: 'Wanted' },
  { id: 'downloading', label: 'Downloading' },
  { id: 'partial', label: 'Partial' },
  { id: 'unreleased', label: 'Not released' },
] as const

export function Library({ type }: { type: MediaType }) {
  const { can } = useMe()
  const [status, setStatus] = useState('')
  const [text, setText] = useState('')
  const [sort, setSort] = useState('title')
  const [bulk, setBulk] = useState(false)
  const q = useQuery({ queryKey: ['library', type, sort], queryFn: () => api.get<LibraryRow[]>(`/library?type=${type}&sort=${sort}`) })
  const noun = type === 'tv' ? 'series' : 'films'
  const rows = useMemo(() => {
    const needle = text.trim().toLowerCase()
    return (q.data ?? []).filter((r) => (!status || r.status === status) && (!needle || r.title.toLowerCase().includes(needle)))
  }, [q.data, status, text])
  const total = q.data?.length ?? 0
  const size = (q.data ?? []).reduce((n, r) => n + r.size_bytes, 0)
  const used = new Set((q.data ?? []).map((r) => r.status))

  return (
    <div>
      <PageHeader
        title={type === 'tv' ? 'Series' : 'Films'}
        subtitle={total > 0 ? `${total} ${type === 'tv' ? 'series' : total === 1 ? 'film' : 'films'}${size > 0 ? ` · ${fmtBytes(size)}` : ''}` : undefined}
        actions={
          <>
            {can('editor') && total > 0 && (
              <Button icon={<ListChecks />} aria-pressed={bulk} onClick={() => setBulk(!bulk)}>
                {bulk ? 'Done' : 'Edit many'}
              </Button>
            )}
            {can('requester') && (
              <Button variant="primary" icon={<Plus />} to={`/discover?type=${type}`}>
                {can('editor') ? 'Add' : 'Request'}
              </Button>
            )}
          </>
        }
      />
      {total > 0 && (
        <div className="mb-5 flex flex-wrap items-center gap-2">
          {filters
            .filter((f) => f.id === '' || used.has(f.id))
            .map((f) => (
              <Pill key={f.id} active={status === f.id} onClick={() => setStatus(f.id)}>
                {f.label}
              </Pill>
            ))}
          <div className="ml-auto flex items-center gap-2">
            <div className="relative">
              <Search className="pointer-events-none absolute top-1/2 left-3 size-4 -translate-y-1/2 text-muted" />
              <Input aria-label={`Filter ${noun}`} placeholder="Filter" value={text} onChange={(e) => setText(e.target.value)} className="h-9 w-44 pl-9" />
            </div>
            <Select aria-label="Sort by" value={sort} onChange={(e) => setSort(e.target.value)} className="h-9 w-36">
              <option value="title">Title</option>
              <option value="added">Recently added</option>
              <option value="year">Year</option>
            </Select>
          </div>
        </div>
      )}
      {q.isLoading ? (
        <div className="flex justify-center p-16">
          <Spinner className="size-7" />
        </div>
      ) : q.error ? (
        <ErrorNote>{errorMessage(q.error)}</ErrorNote>
      ) : total === 0 ? (
        <Empty
          icon={type === 'tv' ? <Tv /> : <Clapperboard />}
          title={`No ${noun} yet`}
          action={
            can('requester') && (
              <Button variant="primary" to={`/discover?type=${type}`}>
                Find something to {can('editor') ? 'add' : 'request'}
              </Button>
            )
          }
        >
          Search for a title and Marrow will find it, download it and keep it organised.
        </Empty>
      ) : rows.length === 0 ? (
        <Empty title="Nothing matches">Try a different filter.</Empty>
      ) : bulk ? (
        <LibraryBulk type={type} rows={rows} />
      ) : (
        <PosterGrid>
          {rows.map((r) => (
            <PosterCard
              key={r.id}
              to={`/library/${r.id}`}
              src={r.poster_url}
              title={r.title}
              type={r.media_type}
              subtitle={type === 'tv' ? `${r.year || ''}${r.episode_count ? ` · ${r.episode_have}/${r.episode_count} episodes` : ''}` : r.year || ''}
              badge={<PosterStatus status={r.status} monitored={r.monitored} ended={r.series_status === 'ended'} />}
            />
          ))}
        </PosterGrid>
      )}
    </div>
  )
}
