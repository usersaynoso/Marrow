import { useMutation, useQuery } from '@tanstack/react-query'
import { PartyPopper, Search } from 'lucide-react'
import { useEffect, useMemo, useState } from 'react'
import { Link } from 'react-router'

import { api, errorMessage } from '@/lib/api'
import { fmtAgo, fmtIsoDate, pad2 } from '@/lib/format'
import { sourceNames } from '@/lib/types'
import { Button, Empty, ErrorNote, PageHeader, Panel, Spinner, Tabs } from '@/ui/kit'
import { notify } from '@/ui/toast'

type Row = {
  item_id: number
  media_type: string
  title: string
  year: number
  last_search_at: number | null
  episode_id: number | null
  season_number: number | null
  episode_number: number | null
  episode_title: string | null
  date: string | null
  resolution?: number
  source?: string
  preset_name?: string
}
type Wanted = { kind: 'missing' | 'cutoff'; rows: Row[]; missing: number; cutoff: number }

export function WantedPage() {
  const [kind, setKind] = useState<'missing' | 'cutoff'>('missing')
  const [picked, setPicked] = useState<Set<number>>(new Set())
  const q = useQuery({ queryKey: ['wanted', kind], queryFn: () => api.get<Wanted>(`/wanted?kind=${kind}&limit=500`) })
  useEffect(() => setPicked(new Set()), [kind])
  const rows = q.data?.rows ?? []
  const titles = useMemo(() => [...new Set(rows.map((r) => r.item_id))], [rows])
  const search = useMutation({
    mutationFn: (ids: number[]) => api.post<{ started: number }>('/wanted/search', { item_ids: ids, upgrades: kind === 'cutoff' }),
    onSuccess: (d) => (notify.info(`Searching ${d.started} ${d.started === 1 ? 'title' : 'titles'}`, 'This runs in the background. Grabs show up in Activity.'), setPicked(new Set())),
    onError: (e) => notify.error(errorMessage(e)),
  })
  const toggle = (id: number) => {
    const next = new Set(picked)
    if (next.has(id)) next.delete(id)
    else next.add(id)
    setPicked(next)
  }
  const allPicked = titles.length > 0 && titles.every((id) => picked.has(id))

  return (
    <div>
      <PageHeader
        title="Wanted"
        subtitle={kind === 'missing' ? 'Monitored films and aired episodes that are not in the library yet.' : 'Files that are below the quality their preset is aiming for.'}
        actions={
          rows.length > 0 && (
            <>
              {picked.size > 0 && (
                <Button icon={<Search />} loading={search.isPending} onClick={() => search.mutate([...picked])}>
                  Search {picked.size} selected
                </Button>
              )}
              <Button variant="primary" icon={<Search />} loading={search.isPending} onClick={() => search.mutate(titles)}>
                Search all
              </Button>
            </>
          )
        }
      />
      <Tabs
        label="List"
        className="mb-5"
        value={kind}
        onChange={setKind}
        options={[
          { value: 'missing', label: `Missing${q.data ? ` (${q.data.missing})` : ''}` },
          { value: 'cutoff', label: `Could be better${q.data ? ` (${q.data.cutoff})` : ''}` },
        ]}
      />
      {q.isLoading ? (
        <div className="flex justify-center p-16">
          <Spinner className="size-7" />
        </div>
      ) : q.error ? (
        <ErrorNote>{errorMessage(q.error)}</ErrorNote>
      ) : rows.length === 0 ? (
        <Empty icon={<PartyPopper />} title={kind === 'missing' ? 'Nothing is missing' : 'Nothing to improve'}>
          {kind === 'missing' ? 'Every monitored title that is out is in the library.' : 'Every file meets its preset, or upgrades are switched off.'}
        </Empty>
      ) : (
        <Panel className="overflow-x-auto">
          <table className="w-full text-left text-sm">
            <thead className="border-b border-line text-[12px] text-muted">
              <tr>
                <th className="w-10 px-4 py-2.5">
                  <input type="checkbox" aria-label="Select all" checked={allPicked} onChange={() => setPicked(allPicked ? new Set() : new Set(titles))} className="size-4 accent-(--accent)" />
                </th>
                <th className="px-2 py-2.5 font-semibold">Title</th>
                <th className="px-2 py-2.5 font-semibold">{kind === 'missing' ? 'Out since' : 'Has now'}</th>
                <th className="px-4 py-2.5 text-right font-semibold">Last searched</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-line">
              {rows.map((r, i) => (
                <tr key={`${r.item_id}-${r.episode_id ?? 0}-${i}`}>
                  <td className="px-4 py-2.5">
                    <input type="checkbox" aria-label={`Select ${r.title}`} checked={picked.has(r.item_id)} onChange={() => toggle(r.item_id)} className="size-4 accent-(--accent)" />
                  </td>
                  <td className="px-2 py-2.5">
                    <Link to={`/library/${r.item_id}`} className="font-medium hover:text-accent">
                      {r.title}
                    </Link>
                    {r.season_number != null ? (
                      <span className="text-muted">
                        {' '}
                        {r.season_number}x{pad2(r.episode_number ?? 0)}
                        {r.episode_title ? ` · ${r.episode_title}` : ''}
                      </span>
                    ) : (
                      r.year > 0 && <span className="text-muted"> {r.year}</span>
                    )}
                  </td>
                  <td className="px-2 py-2.5 whitespace-nowrap text-muted">
                    {kind === 'missing' ? fmtIsoDate(r.date) || 'Unknown' : `${r.resolution ? `${r.resolution}p` : ''} ${sourceNames[r.source ?? ''] ?? r.source ?? ''}`.trim() || 'Unknown quality'}
                  </td>
                  <td className="px-4 py-2.5 text-right whitespace-nowrap text-muted">{fmtAgo(r.last_search_at)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </Panel>
      )}
      {q.data && rows.length >= 500 && <p className="mt-3 text-center text-[13px] text-muted">Showing the first 500.</p>}
    </div>
  )
}
