import { useQuery } from '@tanstack/react-query'
import { Search, X } from 'lucide-react'
import { useEffect, useState, type ReactNode } from 'react'
import { Link } from 'react-router'

import { api } from '@/lib/api'
import { useMe } from '@/lib/session'
import type { Discovered, LibraryRow } from '@/lib/types'
import { Input, Spinner } from '@/ui/kit'
import { AddDrawer, PosterStatus } from '@/ui/media'

type Found = { library: LibraryRow[]; discover: Discovered[] }

const MOST = 6

function Thumb({ src }: { src: string }) {
  return src ? <img src={src} alt="" loading="lazy" className="h-12 w-8 shrink-0 rounded-md bg-ink/8 object-cover" /> : <span className="h-12 w-8 shrink-0 rounded-md bg-ink/8" />
}

const row = 'flex w-full cursor-pointer items-center gap-2.5 rounded-xl px-2 py-1.5 text-left hover:bg-ink/6 focus-visible:bg-ink/6'

function Label({ title, year, type, children }: { title: string; year: number; type: string; children?: ReactNode }) {
  return (
    <span className="min-w-0">
      <span className="block truncate text-[13px] font-medium">{title}</span>
      <span className="block text-xs text-muted">
        {type === 'tv' ? 'Series' : 'Film'}
        {year ? ` · ${year}` : ''}
      </span>
      {children && <span className="mt-1 block">{children}</span>}
    </span>
  )
}

/** The side menu's search: what is in the library, and what could be added, listed underneath. */
export function SideSearch({ onNavigate }: { onNavigate?: () => void }) {
  const { can } = useMe()
  const [text, setText] = useState('')
  const [term, setTerm] = useState('')
  const [target, setTarget] = useState<Discovered | null>(null)
  useEffect(() => {
    const t = setTimeout(() => setTerm(text.trim()), 300)
    return () => clearTimeout(t)
  }, [text])
  const searching = term.length >= 2
  const found = useQuery({ queryKey: ['search', term], queryFn: () => api.get<Found>(`/search?q=${encodeURIComponent(term)}`), enabled: searching })
  const mine = (found.data?.library ?? []).slice(0, MOST)
  const others = can('requester') ? (found.data?.discover ?? []).filter((d) => !d.library_id).slice(0, MOST) : []
  const clear = () => (setText(''), setTerm(''))

  return (
    <div>
      <div role="search" className="relative">
        <Search className="pointer-events-none absolute top-1/2 left-3 size-4 -translate-y-1/2 text-muted" />
        <Input
          type="search"
          aria-label="Search films and series"
          placeholder="Search"
          value={text}
          onChange={(e) => setText(e.target.value)}
          onKeyDown={(e) => e.key === 'Escape' && clear()}
          className="h-10 pr-9 pl-9 [&::-webkit-search-cancel-button]:hidden"
        />
        {text && (
          <button type="button" aria-label="Clear search" onClick={clear} className="absolute top-1/2 right-2 flex size-6 -translate-y-1/2 cursor-pointer items-center justify-center rounded-full text-muted hover:bg-ink/8 hover:text-ink">
            <X className="size-3.5" />
          </button>
        )}
      </div>

      {searching && (
        <div aria-label="Search results" role="region" aria-live="polite" className="mt-2 mb-1">
          {found.isLoading ? (
            <div className="flex justify-center py-4">
              <Spinner className="size-5" />
            </div>
          ) : found.isError ? (
            <p className="px-2 py-2 text-[13px] text-bad">The search did not work. Try again.</p>
          ) : mine.length + others.length === 0 ? (
            <p className="px-2 py-2 text-[13px] text-muted">Nothing found for "{term}".</p>
          ) : (
            <>
              {mine.length > 0 && (
                <>
                  <p className="mb-1 px-2 text-[11px] font-semibold tracking-[0.08em] text-muted uppercase">In your library</p>
                  <ul>
                    {mine.map((r) => (
                      <li key={r.id}>
                        <Link
                          to={`/library/${r.id}`}
                          className={row}
                          onClick={() => {
                            clear()
                            onNavigate?.()
                          }}
                        >
                          <Thumb src={r.poster_url} />
                          <Label title={r.title} year={r.year} type={r.media_type}>
                            <PosterStatus status={r.status} monitored={r.monitored} ended={r.series_status === 'ended'} />
                          </Label>
                        </Link>
                      </li>
                    ))}
                  </ul>
                </>
              )}
              {others.length > 0 && (
                <>
                  <p className={`mb-1 px-2 text-[11px] font-semibold tracking-[0.08em] text-muted uppercase ${mine.length > 0 ? 'mt-3' : ''}`}>Not in your library yet</p>
                  <ul>
                    {others.map((d) => (
                      <li key={`${d.media_type}-${d.tmdb_id}`}>
                        <button type="button" className={row} onClick={() => setTarget(d)} aria-label={`${can('editor') ? 'Add' : 'Request'} ${d.title}${d.year ? ` (${d.year})` : ''}`}>
                          <Thumb src={d.poster_url} />
                          <Label title={d.title} year={d.year} type={d.media_type} />
                        </button>
                      </li>
                    ))}
                  </ul>
                </>
              )}
            </>
          )}
        </div>
      )}
      <AddDrawer target={target} onClose={() => setTarget(null)} />
    </div>
  )
}
