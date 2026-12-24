import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { ArrowDownToLine, ArrowUpToLine, Ban, Download, Eraser, History as HistoryIcon, Pause, Play, Trash2, RotateCw, ShieldOff } from 'lucide-react'
import { useCallback, useState } from 'react'
import { Link } from 'react-router'

import { WatchButton } from '@/features/watch'
import { api, errorMessage } from '@/lib/api'
import { fmtAgo, fmtBytes, fmtDuration } from '@/lib/format'
import { useTopic } from '@/lib/live'
import { useMe } from '@/lib/session'
import type { HistoryRow, QueueItem } from '@/lib/types'
import { Badge, Button, Checkbox, Empty, ErrorNote, IconButton, PageHeader, Panel, Pill, Spinner, Tabs } from '@/ui/kit'
import { Modal } from '@/ui/overlay'
import { notify } from '@/ui/toast'

type Tab = 'queue' | 'history' | 'blocklist'
type Live = { speed?: number; eta?: number }

const statusTone: Record<QueueItem['status'], 'neutral' | 'accent' | 'good' | 'bad' | 'warn'> = { queued: 'neutral', downloading: 'accent', completed: 'accent', importing: 'accent', imported: 'good', failed: 'bad', quarantined: 'warn', stalled: 'warn' }
const statusName: Record<QueueItem['status'], string> = { queued: 'Queued', downloading: 'Downloading', completed: 'Waiting to import', importing: 'Importing', imported: 'Imported', failed: 'Failed', quarantined: 'Needs a look', stalled: 'Stalled' }

function ItemLink({ id, title }: { id: number | null; title: string | null }) {
  if (!id || !title) return <span className="text-muted">Removed title</span>
  return (
    <Link to={`/library/${id}`} className="font-medium hover:text-accent">
      {title}
    </Link>
  )
}

function Queue() {
  const qc = useQueryClient()
  const q = useQuery({ queryKey: ['queue'], queryFn: () => api.get<QueueItem[]>('/queue'), refetchInterval: 30000 })
  const [live, setLive] = useState<Record<number, Live>>({})
  const [removing, setRemoving] = useState<QueueItem | null>(null)
  const [blocklist, setBlocklist] = useState(false)
  // Which download client's jobs to show; null shows them all.
  const [client, setClient] = useState<number | null>(null)
  // Speed and time left arrive on the event stream, not in the table.
  useTopic(
    'queue',
    useCallback((d: unknown) => {
      const e = d as { op?: string; id?: number; speed?: number; eta?: number }
      if (e.op === 'progress' && e.id) setLive((cur) => ({ ...cur, [e.id!]: { speed: e.speed, eta: e.eta } }))
    }, []),
  )
  const remove = useMutation({
    mutationFn: () => api.del(`/queue/${removing!.id}?blocklist=${blocklist}`),
    onSuccess: () => (setRemoving(null), setBlocklist(false), void qc.invalidateQueries({ queryKey: ['queue'] })),
    onError: (e) => notify.error(errorMessage(e)),
  })
  const retry = useMutation({
    mutationFn: (v: { id: number; force: boolean }) => api.post(`/queue/${v.id}/import`, { force: v.force }),
    onSuccess: () => (notify.info('Import started'), void qc.invalidateQueries({ queryKey: ['queue'] })),
    onError: (e) => notify.error('Could not start the import', errorMessage(e)),
  })
  const control = useMutation({
    mutationFn: (v: { id: number; action: 'pause' | 'resume' | 'top' | 'bottom' }) => api.post(`/queue/${v.id}/control`, { action: v.action }),
    onSuccess: (_, v) => {
      if (v.action === 'top') notify.success('Moved to the front of the queue')
      if (v.action === 'bottom') notify.success('Moved to the back of the queue')
      void qc.invalidateQueries({ queryKey: ['queue'] })
    },
    onError: (e) => notify.error('The download client would not do that', errorMessage(e)),
  })
  // Clearing: imported downloads always, failed ones when the box is ticked.
  const [clearing, setClearing] = useState(false)
  const [clearFailed, setClearFailed] = useState(false)
  const clear = useMutation({
    mutationFn: () => api.post<{ removed: number }>('/queue/clear', { failed: clearFailed }),
    onSuccess: (r) => {
      setClearing(false)
      setClearFailed(false)
      notify.success(r.removed === 1 ? '1 download cleared' : `${r.removed} downloads cleared`)
      void qc.invalidateQueries({ queryKey: ['queue'] })
    },
    onError: (e) => notify.error('Could not clear the queue', errorMessage(e)),
  })
  if (q.isLoading) return <Spinner />
  if (q.error) return <ErrorNote>{errorMessage(q.error)}</ErrorNote>
  if (!q.data?.length)
    return (
      <Panel>
        <Empty icon={<Download />} title="Nothing is downloading">
          Releases appear here from the moment they are grabbed until they are in the library.
        </Empty>
      </Panel>
    )
  // One filter per download client that has something in the queue.
  const clients = new Map<number, { name: string; count: number }>()
  for (const row of q.data) {
    if (row.client_id === null) continue
    const c = clients.get(row.client_id) ?? { name: row.client_name ?? 'Unnamed client', count: 0 }
    clients.set(row.client_id, { ...c, count: c.count + 1 })
  }
  const shown = client !== null && clients.has(client) ? q.data.filter((row) => row.client_id === client) : q.data
  const imported = q.data.filter((row) => row.status === 'imported').length
  const failed = q.data.filter((row) => row.status === 'failed').length
  const toClear = imported + (clearFailed ? failed : 0)
  return (
    <>
      {imported + failed > 0 && (
        <div className="mb-4 flex justify-end">
          <Button size="sm" icon={<Eraser />} onClick={() => setClearing(true)}>
            Clear finished
          </Button>
        </div>
      )}
      {clients.size > 1 && (
        <div className="mb-4 flex flex-wrap gap-2" role="group" aria-label="Show downloads from">
          <Pill active={shown === q.data} onClick={() => setClient(null)}>
            All ({q.data.length})
          </Pill>
          {[...clients.entries()].map(([id, c]) => (
            <Pill key={id} active={shown !== q.data && client === id} onClick={() => setClient(id)}>
              {c.name} ({c.count})
            </Pill>
          ))}
        </div>
      )}
      <Panel className="overflow-x-auto">
        <table className="data">
          <thead>
            <tr>
              <th>Title</th>
              <th>Release</th>
              <th>Progress</th>
              <th>State</th>
              <th />
            </tr>
          </thead>
          <tbody>
            {shown.map((row) => {
              const l = live[row.id]
              const active = row.status === 'downloading' || row.status === 'queued' || row.status === 'stalled'
              const pct = Math.round(row.progress * 100)
              const paused = active && row.paused
              // A watch folder only takes files: it has nothing to pause or reorder.
              const controllable = active && row.client_id !== null && row.client_kind !== 'blackhole'
              return (
                <tr key={row.id}>
                  <td className="whitespace-nowrap">
                    <ItemLink id={row.media_item_id} title={row.item_title} />
                    {!!row.episode_ids?.length && <span className="ml-2 text-xs text-muted">{row.episode_ids.length === 1 ? '1 episode' : `${row.episode_ids.length} episodes`}</span>}
                  </td>
                  <td className="max-w-md">
                    <p className="truncate font-mono text-xs" title={row.release_title}>
                      {row.release_title}
                    </p>
                    <p className="mt-0.5 text-xs text-muted">
                      {[fmtBytes(row.size_bytes), row.indexer_name, row.client_name].filter(Boolean).join(' · ')}
                    </p>
                  </td>
                  <td className="w-48">
                    {active ? (
                      <>
                        <div className="h-1.5 overflow-hidden rounded-full bg-ink/10" role="progressbar" aria-valuenow={pct} aria-valuemin={0} aria-valuemax={100} aria-label={`${row.release_title} progress`}>
                          <div className="h-full rounded-full bg-accent transition-[width] duration-500" style={{ width: `${pct}%` }} />
                        </div>
                        <p className="mt-1 text-xs text-muted tabular-nums">
                          {pct}%{l?.speed ? ` · ${fmtBytes(l.speed)}/s` : ''}
                          {l?.eta && l.eta > 0 ? ` · ${fmtDuration(l.eta)} left` : ''}
                        </p>
                      </>
                    ) : (
                      <span className="text-xs text-muted">{fmtAgo(row.updated_at)}</span>
                    )}
                  </td>
                  <td className="max-w-xs">
                    <Badge tone={paused ? 'warn' : statusTone[row.status]}>{paused ? 'Paused' : statusName[row.status]}</Badge>
                    {(row.error || row.quarantine_reason) && (
                      <p className="mt-1 text-xs text-muted" title={row.error || row.quarantine_reason}>
                        {row.error || row.quarantine_reason}
                      </p>
                    )}
                  </td>
                  <td className="whitespace-nowrap text-right">
                    <WatchButton row={row} />
                    {(row.status === 'quarantined' || row.status === 'completed') && (
                      <>
                        <IconButton label="Try the import again" disabled={retry.isPending} onClick={() => retry.mutate({ id: row.id, force: false })}>
                          <RotateCw />
                        </IconButton>
                        {row.status === 'quarantined' && (
                          <IconButton label="Import anyway, overruling the checks" disabled={retry.isPending} onClick={() => retry.mutate({ id: row.id, force: true })}>
                            <ShieldOff />
                          </IconButton>
                        )}
                      </>
                    )}
                    {controllable && (
                      <>
                        <IconButton label={paused ? 'Resume this download' : 'Pause this download'} disabled={control.isPending} onClick={() => control.mutate({ id: row.id, action: paused ? 'resume' : 'pause' })}>
                          {paused ? <Play /> : <Pause />}
                        </IconButton>
                        <IconButton label="Download this next: move it to the front of the queue" disabled={control.isPending} onClick={() => control.mutate({ id: row.id, action: 'top' })}>
                          <ArrowUpToLine />
                        </IconButton>
                        <IconButton label="Download this last: move it to the back of the queue" disabled={control.isPending} onClick={() => control.mutate({ id: row.id, action: 'bottom' })}>
                          <ArrowDownToLine />
                        </IconButton>
                      </>
                    )}
                    <IconButton label="Remove from the queue" onClick={() => setRemoving(row)}>
                      <Trash2 />
                    </IconButton>
                  </td>
                </tr>
              )
            })}
          </tbody>
        </table>
      </Panel>
      <Modal
        open={clearing}
        onClose={() => setClearing(false)}
        title="Clear finished downloads?"
        footer={
          <>
            <Button variant="quiet" onClick={() => setClearing(false)}>
              Cancel
            </Button>
            <Button variant="primary" disabled={toClear === 0} loading={clear.isPending} onClick={() => clear.mutate()}>
              {toClear === 1 ? 'Clear 1 download' : `Clear ${toClear} downloads`}
            </Button>
          </>
        }
      >
        <p className="mb-3 text-sm text-muted">
          {imported === 1 ? '1 imported download is' : `${imported} imported downloads are`} taken off this list. The files stay in your library.
        </p>
        <Checkbox checked={clearFailed} onChange={setClearFailed} disabled={failed === 0} label={failed === 0 ? 'Also clear failed downloads (there are none)' : `Also clear failed downloads (${failed})`} />
        {clearFailed && failed > 0 && <p className="mt-2 text-[13px] text-muted">Anything a failed download left in its download client is removed with it.</p>}
      </Modal>
      <Modal
        open={removing !== null}
        onClose={() => setRemoving(null)}
        title="Remove this download?"
        description={removing?.release_title}
        footer={
          <>
            <Button variant="quiet" onClick={() => setRemoving(null)}>
              Cancel
            </Button>
            <Button variant="danger" loading={remove.isPending} onClick={() => remove.mutate()}>
              Remove
            </Button>
          </>
        }
      >
        <p className="mb-3 text-sm text-muted">It is removed from the download client along with any data downloaded so far.</p>
        {removing && removing.status !== 'failed' && removing.status !== 'imported' && <Checkbox checked={blocklist} onChange={setBlocklist} label="Never grab this release again, and look for another" />}
      </Modal>
    </>
  )
}

const eventName: Record<string, string> = { grabbed: 'Grabbed', imported: 'Imported', upgraded: 'Upgraded', failed: 'Failed', quarantined: 'Set aside', trashed: 'Moved to trash', deleted: 'Deleted', restored: 'Restored' }
const eventTone: Record<string, 'neutral' | 'accent' | 'good' | 'bad' | 'warn'> = { grabbed: 'accent', imported: 'good', upgraded: 'good', failed: 'bad', quarantined: 'warn', trashed: 'neutral', deleted: 'neutral', restored: 'good' }

export function HistoryTable({ item }: { item?: number }) {
  const q = useQuery({ queryKey: ['history', item ?? 'all'], queryFn: () => api.get<HistoryRow[]>(`/history?limit=200${item ? `&item=${item}` : ''}`) })
  if (q.isLoading) return <Spinner />
  if (q.error) return <ErrorNote>{errorMessage(q.error)}</ErrorNote>
  if (!q.data?.length)
    return (
      <Panel>
        <Empty icon={<HistoryIcon />} title="No history yet">
          Every grab, import and failure is recorded here.
        </Empty>
      </Panel>
    )
  return (
    <Panel className="overflow-x-auto">
      <table className="data">
        <thead>
          <tr>
            <th>When</th>
            <th>Event</th>
            {!item && <th>Title</th>}
            <th>Release</th>
          </tr>
        </thead>
        <tbody>
          {q.data.map((h) => {
            const reason = typeof h.details?.reason === 'string' ? h.details.reason : ''
            return (
              <tr key={h.id}>
                <td className="whitespace-nowrap text-muted">{fmtAgo(h.created_at)}</td>
                <td>
                  <Badge tone={eventTone[h.event] ?? 'neutral'}>{eventName[h.event] ?? h.event}</Badge>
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
                  <p className="mt-0.5 text-xs text-muted">{[h.size_bytes ? fmtBytes(h.size_bytes) : '', typeof h.details?.indexer === 'string' ? h.details.indexer : '', reason].filter(Boolean).join(' · ')}</p>
                </td>
              </tr>
            )
          })}
        </tbody>
      </table>
    </Panel>
  )
}

type Blocked = { id: number; media_item_id: number | null; release_title: string; reason: string; created_at: number; item_title: string | null }

function Blocklist() {
  const qc = useQueryClient()
  const { can } = useMe()
  const q = useQuery({ queryKey: ['blocklist'], queryFn: () => api.get<Blocked[]>('/blocklist') })
  const refresh = () => void qc.invalidateQueries({ queryKey: ['blocklist'] })
  const remove = useMutation({ mutationFn: (id: number) => api.del(`/blocklist/${id}`), onSuccess: refresh, onError: (e) => notify.error(errorMessage(e)) })
  const clear = useMutation({ mutationFn: () => api.del('/blocklist'), onSuccess: refresh, onError: (e) => notify.error(errorMessage(e)) })
  if (q.isLoading) return <Spinner />
  if (q.error) return <ErrorNote>{errorMessage(q.error)}</ErrorNote>
  if (!q.data?.length)
    return (
      <Panel>
        <Empty icon={<Ban />} title="Nothing is blocked">
          Releases that fail, stall or turn out to be fakes land here so they are never grabbed twice, along with any you block when deleting a file.
        </Empty>
      </Panel>
    )
  return (
    <>
      {can('admin') && (
        <div className="mb-3 flex justify-end">
          <Button variant="quiet" size="sm" loading={clear.isPending} onClick={() => clear.mutate()}>
            Clear all
          </Button>
        </div>
      )}
      <Panel className="overflow-x-auto">
        <table className="data">
          <thead>
            <tr>
              <th>When</th>
              <th>Title</th>
              <th>Release</th>
              <th />
            </tr>
          </thead>
          <tbody>
            {q.data.map((b) => (
              <tr key={b.id}>
                <td className="whitespace-nowrap text-muted">{fmtAgo(b.created_at)}</td>
                <td className="whitespace-nowrap">
                  <ItemLink id={b.media_item_id} title={b.item_title} />
                </td>
                <td className="max-w-lg">
                  <p className="truncate font-mono text-xs" title={b.release_title}>
                    {b.release_title}
                  </p>
                  <p className="mt-0.5 text-xs text-muted">{b.reason}</p>
                </td>
                <td className="text-right">
                  <IconButton label="Allow this release again" onClick={() => remove.mutate(b.id)}>
                    <Trash2 />
                  </IconButton>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </Panel>
    </>
  )
}

export function Activity() {
  const [tab, setTab] = useState<Tab>('queue')
  return (
    <>
      <PageHeader
        title="Activity"
        subtitle="What Marrow is downloading, and what it has done."
        actions={
          <Tabs
            label="Activity view"
            value={tab}
            onChange={setTab}
            options={[
              { value: 'queue', label: 'Queue' },
              { value: 'history', label: 'History' },
              { value: 'blocklist', label: 'Blocklist' },
            ]}
          />
        }
      />
      {tab === 'queue' ? <Queue /> : tab === 'history' ? <HistoryTable /> : <Blocklist />}
    </>
  )
}
