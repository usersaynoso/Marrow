import { keepPreviousData, useInfiniteQuery, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Ban, History as HistoryIcon } from 'lucide-react'

import { api, errorMessage } from '@/lib/api'
import { fmtBytes, fmtDate } from '@/lib/format'
import type { HistoryRow } from '@/lib/types'
import { Badge, Button, Empty, ErrorNote, IconButton, Panel, Pill, Spinner } from '@/ui/kit'
import { notify } from '@/ui/toast'
import { Ago, FilterBox, ItemLink, useFilters } from './ActivityParts'

const eventName: Record<string, string> = { grabbed: 'Grabbed', imported: 'Imported', upgraded: 'Upgraded', failed: 'Failed', quarantined: 'Set aside', skipped: 'Not imported', trashed: 'Moved to trash', deleted: 'Deleted', purged: 'Deleted for good', restored: 'Restored' }
const eventTone: Record<string, 'neutral' | 'accent' | 'good' | 'bad' | 'warn'> = { grabbed: 'accent', imported: 'good', upgraded: 'good', failed: 'bad', quarantined: 'warn', skipped: 'neutral', trashed: 'neutral', deleted: 'bad', purged: 'neutral', restored: 'good' }

const PAGE = 100

const isText = (v: unknown): v is string => typeof v === 'string' && v !== ''

/** The small print under a release: what for, how big, where from, by whom and why. */
function notes(h: HistoryRow): string {
  const d = h.details ?? {}
  const why = isText(d.reason) ? `${d.reason}${isText(d.by) ? ` by ${d.by}` : ''}` : ''
  // Once it has been put back or has gone for good, a later entry says so.
  const where = typeof d.trash_until !== 'number' ? '' : h.in_trash ? `in the trash until ${fmtDate(d.trash_until)}` : 'moved to the trash'
  return [
    h.episode_label,
    h.size_bytes ? fmtBytes(h.size_bytes) : '',
    isText(d.indexer) ? d.indexer : '',
    [why, where].filter(Boolean).join(', '),
  ]
    .filter(Boolean)
    .join(' · ')
}

export function HistoryTable({ item, event = '', text = '' }: { item?: number; event?: string; text?: string }) {
  const qc = useQueryClient()
  const q = useInfiniteQuery({
    queryKey: ['history', item ?? 'all', event, text],
    queryFn: ({ pageParam }) => {
      // One more than is shown says whether there is another page.
      const p = new URLSearchParams({ limit: String(PAGE + 1) })
      if (item) p.set('item', String(item))
      if (event) p.set('event', event)
      if (text) p.set('q', text)
      if (pageParam) p.set('before', String(pageParam))
      return api.get<HistoryRow[]>(`/history?${p}`)
    },
    initialPageParam: 0,
    getNextPageParam: (page) => (page.length > PAGE ? page[PAGE - 1].id : undefined),
    placeholderData: keepPreviousData,
  })
  const block = useMutation({
    mutationFn: (h: HistoryRow) => api.post(`/history/${h.id}/block`),
    onSuccess: () => {
      notify.success('Release blocked', 'It will not be grabbed again. Anything already downloaded stays.')
      void qc.invalidateQueries({ queryKey: ['history'] })
      void qc.invalidateQueries({ queryKey: ['blocklist'] })
    },
    onError: (e) => notify.error('Could not block that release', errorMessage(e)),
  })
  if (q.isLoading) return <Spinner />
  if (q.error && !q.data) return <ErrorNote>{errorMessage(q.error)}</ErrorNote>
  const rows = q.data?.pages.flatMap((page) => page.slice(0, PAGE)) ?? []
  if (!rows.length)
    return (
      <Panel>
        {event || text ? (
          <Empty icon={<HistoryIcon />} title="Nothing matches">
            No entry in the history fits these filters.
          </Empty>
        ) : (
          <Empty icon={<HistoryIcon />} title="No history yet">
            Every grab, import, failure and deletion is recorded here.
          </Empty>
        )}
      </Panel>
    )
  return (
    <>
      <Panel className="overflow-x-auto">
        <table className="data">
          <thead>
            <tr>
              <th>When</th>
              <th>Event</th>
              {!item && <th>Title</th>}
              <th>Release</th>
              <th>
                <span className="sr-only">Actions</span>
              </th>
            </tr>
          </thead>
          <tbody>
            {rows.map((h) => {
              const label = h.event === 'deleted' && h.details?.blocked === true ? 'Deleted and blocked' : (eventName[h.event] ?? h.event)
              return (
                <tr key={h.id}>
                  <td className="whitespace-nowrap text-muted">
                    <Ago at={h.created_at} />
                  </td>
                  <td>
                    <Badge tone={h.gone ? 'neutral' : (eventTone[h.event] ?? 'neutral')}>{label}</Badge>
                    {h.gone && <p className="mt-1 text-xs whitespace-nowrap text-muted">No longer in the library</p>}
                  </td>
                  {!item && (
                    <td className="whitespace-nowrap">
                      <ItemLink id={h.media_item_id} title={h.item_title} />
                    </td>
                  )}
                  <td className="max-w-lg">
                    <p className="truncate font-mono text-xs" title={h.release_title}>
                      {h.release_title}
                    </p>
                    <p className="mt-0.5 text-xs text-muted">{notes(h)}</p>
                  </td>
                  <td className="text-right whitespace-nowrap">
                    {h.blocked ? (
                      <span className="text-xs text-muted">Blocked</span>
                    ) : (
                      h.can_block && (
                        <IconButton label="Block this release, so it is never grabbed again" disabled={block.isPending} onClick={() => block.mutate(h)}>
                          <Ban />
                        </IconButton>
                      )
                    )}
                  </td>
                </tr>
              )
            })}
          </tbody>
        </table>
      </Panel>
      {q.hasNextPage && (
        <div className="mt-4 flex justify-center">
          <Button loading={q.isFetchingNextPage} onClick={() => void q.fetchNextPage()}>
            Load more
          </Button>
        </div>
      )}
    </>
  )
}

/** The whole history, with its filters. */
export function History() {
  const { get, set } = useFilters()
  const text = get('q')
  const event = eventName[get('event')] ? get('event') : ''
  const counts = useQuery({ queryKey: ['history', 'events', text], queryFn: () => api.get<Record<string, number>>(`/history/events?q=${encodeURIComponent(text)}`), placeholderData: keepPreviousData })
  const n = counts.data ?? {}
  const kinds = Object.keys(eventName).filter((k) => n[k] || k === event)
  return (
    <>
      <div className="mb-4 flex flex-wrap items-center justify-between gap-3">
        <div className="flex flex-wrap gap-2" role="group" aria-label="Show events">
          {(kinds.length > 1 || event) && (
            <>
              <Pill active={!event} onClick={() => set({ event: null })}>
                All ({Object.values(n).reduce((a, b) => a + b, 0)})
              </Pill>
              {kinds.map((k) => (
                <Pill key={k} active={event === k} onClick={() => set({ event: k })}>
                  {eventName[k]} ({n[k] ?? 0})
                </Pill>
              ))}
            </>
          )}
        </div>
        <FilterBox label="Filter by title or release" value={text} onChange={(v) => set({ q: v })} />
      </div>
      <HistoryTable event={event} text={text} />
    </>
  )
}
