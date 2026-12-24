import { useMutation, useQueryClient } from '@tanstack/react-query'
import { ArrowDownToLine, ArrowUpToLine, Download, Eraser, Pause, Play, RefreshCw, RotateCw, ShieldOff, Trash2 } from 'lucide-react'
import { useCallback, useState } from 'react'
import { useSearchParams } from 'react-router'

import { WatchButton } from '@/features/watch'
import { api, errorMessage } from '@/lib/api'
import { fmtBytes, fmtDateTime, fmtDuration } from '@/lib/format'
import { onItsWay, queueState, useQueue, type QueueState } from '@/lib/queue'
import type { QueueItem } from '@/lib/types'
import { Badge, Button, Checkbox, Empty, ErrorNote, IconButton, PageHeader, Panel, Pill, Spinner, Tabs } from '@/ui/kit'
import { Modal } from '@/ui/overlay'
import { notify } from '@/ui/toast'
import { Blocklist } from './ActivityBlocklist'
import { History } from './ActivityHistory'
import { Ago, FilterBox, ItemLink, PickBox, useFilters, usePicked } from './ActivityParts'

export { HistoryTable } from './ActivityHistory'

type Tab = 'queue' | 'history' | 'blocklist'

const statusTone: Record<QueueState, 'neutral' | 'accent' | 'good' | 'bad' | 'warn'> = { queued: 'neutral', downloading: 'accent', paused: 'warn', completed: 'accent', importing: 'accent', imported: 'good', failed: 'bad', quarantined: 'warn', stalled: 'warn' }
const statusName: Record<QueueState, string> = { queued: 'Queued', downloading: 'Downloading', paused: 'Paused', completed: 'Waiting to import', importing: 'Importing', imported: 'Imported', failed: 'Failed', quarantined: 'Needs a look', stalled: 'Stalled' }
const stateOrder: QueueState[] = ['downloading', 'queued', 'paused', 'stalled', 'completed', 'importing', 'quarantined', 'failed', 'imported']

// A watch folder only takes files: it has nothing to pause or reorder.
const controllable = (row: QueueItem) => onItsWay(row) && row.client_id !== null && row.client_kind !== 'blackhole'
const importable = (row: QueueItem) => row.status === 'quarantined' || row.status === 'completed'
const retryable = (row: QueueItem) => row.status === 'failed' && row.media_item_id !== null
/** Removing it can also block the release and look for another. */
const replaceable = (row: QueueItem) => row.status !== 'failed' && row.status !== 'imported'

const fmtWait = (seconds: number) => (seconds < 60 ? 'under a minute' : fmtDuration(seconds))
/** The queue gets a text filter once it is longer than this. */
const LONG = 10
const downloads = (n: number) => (n === 1 ? '1 download' : `${n} downloads`)

/** One line on the whole queue: how many, how fast, how much is left and for how long. */
function Summary({ rows }: { rows: QueueItem[] }) {
  const active = rows.filter(onItsWay)
  const running = active.filter((row) => !row.paused)
  if (!active.length) return null
  const count = (s: QueueState) => active.filter((row) => queueState(row) === s).length
  const speed = running.reduce((sum, row) => sum + (row.speed ?? 0), 0)
  const remaining = running.reduce((sum, row) => sum + row.size_bytes * (1 - row.progress), 0)
  // A finish can only be worked out when everything is moving and measured.
  // The slowest single download can outlast the rest put together.
  const known = speed > 0 && running.every((row) => row.size_bytes > 0 && row.status !== 'stalled' && row.client_kind !== 'blackhole')
  const wait = known ? Math.max(remaining / speed, ...running.map((row) => row.eta ?? 0)) : 0
  const parts = [
    ...(['queued', 'paused', 'stalled'] as const).flatMap((s) => (count(s) ? [`${count(s)} ${statusName[s].toLowerCase()}`] : [])),
    speed > 0 ? `${fmtBytes(speed)}/s` : '',
    remaining > 0 ? `${fmtBytes(remaining)} left` : '',
  ].filter(Boolean)
  return (
    <p className="mb-4 text-sm text-muted tabular-nums">
      <span className="font-semibold text-ink">{count('downloading')} downloading</span>
      {parts.map((p) => ` · ${p}`).join('')}
      {wait > 0 && (
        <span title={`${fmtDateTime(Date.now() / 1000 + wait)}, at this speed${count('paused') ? ', not counting paused downloads' : ''}`}>
          {' · '}all done in {wait < 60 ? '' : 'about '}
          {fmtWait(wait)}
        </span>
      )}
    </p>
  )
}

type BulkAction = 'pause' | 'resume' | 'remove' | 'import' | 'retry'
type BulkResult = { done: number; skipped: number; failed: number; error?: string }
const bulkDone: Record<BulkAction, (n: number) => string> = {
  pause: (n) => `${downloads(n)} paused`,
  resume: (n) => `${downloads(n)} resumed`,
  remove: (n) => `${downloads(n)} removed`,
  import: (n) => (n === 1 ? 'Import started' : `${n} imports started`),
  retry: () => 'Looking for another release',
}

function Queue() {
  const qc = useQueryClient()
  const q = useQueue()
  const { get, set } = useFilters()
  const [removing, setRemoving] = useState<QueueItem[]>([])
  const [blocklist, setBlocklist] = useState(false)
  const askRemove = (rows: QueueItem[]) => (setBlocklist(false), setRemoving(rows))
  const closeRemove = useCallback(() => setRemoving([]), [])
  const refresh = () => void qc.invalidateQueries({ queryKey: ['queue'] })

  // The three filters combine. Each set of pills counts what the others let through.
  const data = q.data ?? []
  const state = stateOrder.find((s) => s === get('state')) ?? null
  const client = Number(get('client')) || null
  const words = get('q').toLowerCase().split(/\s+/).filter(Boolean)
  const inText = data.filter((row) => {
    const text = `${row.item_title ?? ''} ${row.release_title} ${row.episode_label}`.toLowerCase()
    return words.every((w) => text.includes(w))
  })
  const inState = (row: QueueItem) => state === null || queueState(row) === state
  const inClient = (row: QueueItem) => client === null || row.client_id === client
  const shown = inText.filter((row) => inState(row) && inClient(row))
  const filtered = state !== null || client !== null || words.length > 0
  const picked = usePicked(shown)

  const bulk = useMutation({
    mutationFn: (v: { action: BulkAction; ids: number[]; blocklist?: boolean }) => api.post<BulkResult>('/queue/bulk', v),
    onSuccess: (r, v) => {
      if (v.action === 'remove') setRemoving([])
      if (r.failed > 0) notify.error(r.done > 0 ? `${bulkDone[v.action](r.done)}, ${r.failed} could not be` : 'That did not work', r.error)
      else if (r.done === 0) notify.info('Nothing to do', 'Those downloads have moved on since.')
      else notify.success(bulkDone[v.action](r.done), v.action === 'retry' ? 'The one that failed is blocked and off this list.' : undefined)
      if (v.ids.some(picked.has)) picked.clear()
      refresh()
    },
    onError: (e) => notify.error(errorMessage(e)),
  })
  const run = (action: BulkAction, rows: QueueItem[]) => bulk.mutate({ action, ids: rows.map((row) => row.id) })
  const remove = useMutation({
    mutationFn: (row: QueueItem) => api.del(`/queue/${row.id}?blocklist=${blocklist && replaceable(row)}`),
    onSuccess: () => (setRemoving([]), refresh()),
    onError: (e) => notify.error(errorMessage(e)),
  })
  const retry = useMutation({
    mutationFn: (v: { id: number; force: boolean }) => api.post(`/queue/${v.id}/import`, { force: v.force }),
    onSuccess: () => (notify.info('Import started'), refresh()),
    onError: (e) => notify.error('Could not start the import', errorMessage(e)),
  })
  const control = useMutation({
    mutationFn: (v: { id: number; action: 'pause' | 'resume' | 'top' | 'bottom' }) => api.post(`/queue/${v.id}/control`, { action: v.action }),
    onSuccess: (_, v) => {
      if (v.action === 'top') notify.success('Moved to the front of the queue')
      if (v.action === 'bottom') notify.success('Moved to the back of the queue')
      refresh()
    },
    onError: (e) => notify.error('The download client would not do that', errorMessage(e)),
  })
  // Clearing: imported downloads always, failed ones when the box is ticked.
  const [clearing, setClearing] = useState(false)
  const closeClear = useCallback(() => setClearing(false), [])
  const [clearFailed, setClearFailed] = useState(false)
  const clear = useMutation({
    mutationFn: () => api.post<{ removed: number }>('/queue/clear', { failed: clearFailed }),
    onSuccess: (r) => {
      setClearing(false)
      setClearFailed(false)
      notify.success(r.removed === 1 ? '1 download cleared' : `${r.removed} downloads cleared`)
      refresh()
    },
    onError: (e) => notify.error('Could not clear the queue', errorMessage(e)),
  })
  if (q.isLoading) return <Spinner />
  if (q.error && !q.data) return <ErrorNote>{errorMessage(q.error)}</ErrorNote>
  if (!data.length)
    return (
      <Panel>
        <Empty icon={<Download />} title="Nothing is downloading">
          Releases appear here from the moment they are grabbed until they are in the library.
        </Empty>
      </Panel>
    )
  // One filter per download client that has something in the queue.
  const counted = new Set(inText.filter(inState))
  const clients = new Map<number, { name: string; count: number }>()
  for (const row of data) {
    if (row.client_id === null) continue
    const c = clients.get(row.client_id) ?? { name: row.client_name ?? 'Unnamed client', count: 0 }
    clients.set(row.client_id, { ...c, count: c.count + (counted.has(row) ? 1 : 0) })
  }
  // The chosen state keeps its pill when the last download leaves it, so
  // "Pause these" never quietly turns into "Pause all".
  const states = stateOrder.filter((s) => s === state || data.some((row) => queueState(row) === s))
  const inStates = inText.filter(inClient)
  const pausable = shown.filter((row) => controllable(row) && !row.paused)
  const paused = shown.filter((row) => controllable(row) && row.paused)
  const imported = data.filter((row) => row.status === 'imported').length
  const failed = data.filter((row) => row.status === 'failed').length
  const toClear = imported + (clearFailed ? failed : 0)
  const which = (rows: QueueItem[]) => (filtered ? `these (${rows.length})` : 'all')
  const pickedPausable = picked.rows.filter((row) => controllable(row) && !row.paused)
  const pickedPaused = picked.rows.filter((row) => controllable(row) && row.paused)
  const pickedImportable = picked.rows.filter(importable)
  const pickedRetryable = picked.rows.filter(retryable)
  return (
    <>
      <Summary rows={data} />
      {(states.length > 1 || state !== null) && (
        <div className="mb-3 flex flex-wrap gap-2" role="group" aria-label="Show downloads that are">
          <Pill active={state === null} onClick={() => set({ state: null })}>
            All ({inStates.length})
          </Pill>
          {states.map((s) => (
            <Pill key={s} active={state === s} onClick={() => set({ state: s })}>
              {statusName[s]} ({inStates.filter((row) => queueState(row) === s).length})
            </Pill>
          ))}
        </div>
      )}
      {(clients.size > 1 || client !== null) && (
        <div className="mb-3 flex flex-wrap gap-2" role="group" aria-label="Show downloads from">
          <Pill active={client === null} onClick={() => set({ client: null })}>
            {clients.size > 1 ? `All clients (${counted.size})` : 'All clients'}
          </Pill>
          {[...clients.entries()].map(([id, c]) => (
            <Pill key={id} active={client === id} onClick={() => set({ client: String(id) })}>
              {c.name} ({c.count})
            </Pill>
          ))}
        </div>
      )}
      <div className="mb-4 flex flex-wrap items-center gap-2">
        {(data.length > LONG || get('q')) && <FilterBox label="Filter by title or release" value={get('q')} onChange={(v) => set({ q: v })} className="mr-auto" />}
        <div className="ml-auto flex flex-wrap gap-2">
          {pausable.length > 0 && (
            <Button size="sm" icon={<Pause />} disabled={bulk.isPending} onClick={() => run('pause', pausable)}>
              Pause {which(pausable)}
            </Button>
          )}
          {paused.length > 0 && (
            <Button size="sm" icon={<Play />} disabled={bulk.isPending} onClick={() => run('resume', paused)}>
              Resume {which(paused)}
            </Button>
          )}
          {imported + failed > 0 && (
            <Button size="sm" icon={<Eraser />} onClick={() => setClearing(true)}>
              Clear finished
            </Button>
          )}
        </div>
      </div>
      {picked.rows.length > 0 && (
        <Panel className="sticky top-3 z-10 mb-4 flex flex-wrap items-center gap-2.5 p-3" role="group" aria-label="Selected downloads">
          <p className="mr-1 text-sm font-semibold">{picked.rows.length} selected</p>
          {pickedPausable.length > 0 && (
            <Button size="sm" icon={<Pause />} disabled={bulk.isPending} onClick={() => run('pause', pickedPausable)}>
              Pause
            </Button>
          )}
          {pickedPaused.length > 0 && (
            <Button size="sm" icon={<Play />} disabled={bulk.isPending} onClick={() => run('resume', pickedPaused)}>
              Resume
            </Button>
          )}
          {pickedImportable.length > 0 && (
            <Button size="sm" icon={<RotateCw />} disabled={bulk.isPending} onClick={() => run('import', pickedImportable)}>
              Try the import again
            </Button>
          )}
          {pickedRetryable.length > 0 && (
            <Button size="sm" icon={<RefreshCw />} disabled={bulk.isPending} onClick={() => run('retry', pickedRetryable)}>
              Block and look for others
            </Button>
          )}
          <Button size="sm" variant="danger" icon={<Trash2 />} disabled={bulk.isPending} onClick={() => askRemove(picked.rows)}>
            Remove
          </Button>
          <Button size="sm" variant="quiet" className="ml-auto" onClick={picked.clear}>
            Clear selection
          </Button>
        </Panel>
      )}
      {shown.length === 0 && (
        <Panel>
          <Empty icon={<Download />} title="Nothing matches" action={<Button onClick={() => set({ state: null, client: null, q: null })}>Show everything</Button>}>
            No download in the queue fits these filters.
          </Empty>
        </Panel>
      )}
      <Panel className={shown.length === 0 ? 'hidden' : 'overflow-x-auto'}>
        <table className="data">
          <thead>
            <tr>
              <th className="w-10">
                <PickBox label="Select all" checked={picked.all} some={picked.rows.length > 0} onChange={picked.toggleAll} />
              </th>
              <th>Title</th>
              <th>Release</th>
              <th>Progress</th>
              <th>State</th>
              <th>
                <span className="sr-only">Actions</span>
              </th>
            </tr>
          </thead>
          <tbody>
            {shown.map((row) => {
              const active = onItsWay(row)
              const pct = Math.round(row.progress * 100)
              const paused = active && row.paused
              const shownState = queueState(row)
              const canControl = controllable(row)
              const episodes = row.episode_ids?.length ?? 0
              return (
                <tr key={row.id}>
                  <td>
                    <PickBox label={`Select ${row.release_title}`} checked={picked.has(row.id)} onChange={() => picked.toggle(row.id)} />
                  </td>
                  <td className="whitespace-nowrap">
                    <ItemLink id={row.media_item_id} title={row.item_title} />
                    {episodes > 0 && (
                      <span className="ml-2 text-xs text-muted" title={episodes === 1 ? '1 episode' : `${episodes} episodes`}>
                        {row.episode_label || (episodes === 1 ? '1 episode' : `${episodes} episodes`)}
                      </span>
                    )}
                    <p className="mt-0.5 text-xs text-muted">
                      Grabbed <Ago at={row.added_at} />
                    </p>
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
                          {pct}%{row.speed ? ` · ${fmtBytes(row.speed)}/s` : ''}
                          {row.eta ? ` · ${fmtWait(row.eta)} left` : ''}
                        </p>
                      </>
                    ) : (
                      <span className="text-xs text-muted">
                        <Ago at={row.updated_at} />
                      </span>
                    )}
                  </td>
                  <td className="max-w-xs">
                    <Badge tone={statusTone[shownState]}>{statusName[shownState]}</Badge>
                    {row.status === 'stalled' && row.stalled_since && (
                      <p className="mt-1 text-xs text-muted" title={`Since ${fmtDateTime(row.stalled_since)}`}>
                        {`Nothing has arrived for ${fmtWait(Date.now() / 1000 - row.stalled_since)}`}
                      </p>
                    )}
                    {(row.error || row.quarantine_reason) && (
                      <p className="mt-1 text-xs text-muted" title={row.error || row.quarantine_reason}>
                        {row.error || row.quarantine_reason}
                      </p>
                    )}
                  </td>
                  <td className="whitespace-nowrap text-right">
                    <WatchButton row={row} />
                    {importable(row) && (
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
                    {canControl && (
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
                    {retryable(row) && (
                      <IconButton label="Never grab this release again, and look for another" disabled={bulk.isPending} onClick={() => run('retry', [row])}>
                        <RefreshCw />
                      </IconButton>
                    )}
                    <IconButton label="Remove from the queue" onClick={() => askRemove([row])}>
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
        onClose={closeClear}
        title="Clear finished downloads?"
        footer={
          <>
            <Button variant="quiet" onClick={closeClear}>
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
        open={removing.length > 0}
        onClose={closeRemove}
        title={removing.length === 1 ? 'Remove this download?' : `Remove ${downloads(removing.length)}?`}
        description={removing.length === 1 ? removing[0].release_title : undefined}
        footer={
          <>
            <Button variant="quiet" onClick={closeRemove}>
              Cancel
            </Button>
            <Button
              variant="danger"
              loading={remove.isPending || bulk.isPending}
              onClick={() => (removing.length === 1 ? remove.mutate(removing[0]) : bulk.mutate({ action: 'remove', ids: removing.map((row) => row.id), blocklist }))}
            >
              Remove
            </Button>
          </>
        }
      >
        <p className="mb-3 text-sm text-muted">
          {removing.every((row) => row.status === 'imported')
            ? removing.length === 1 ? 'It only leaves this list. The files stay in your library.' : 'They only leave this list. The files stay in your library.'
            : removing.length === 1
              ? 'It is removed from the download client along with any data downloaded so far.'
              : 'They are removed from their download clients along with any data downloaded so far.'}
          {removing.length > 1 && removing.some((row) => row.status === 'imported') && removing.some((row) => row.status !== 'imported') && ' Imported ones only leave this list, and their files stay in your library.'}
        </p>
        {removing.some(replaceable) && <Checkbox checked={blocklist} onChange={setBlocklist} label={removing.length === 1 ? 'Never grab this release again, and look for another' : 'Never grab these releases again, and look for others'} />}
      </Modal>
    </>
  )
}

export function Activity() {
  const [params, setParams] = useSearchParams()
  const tab: Tab = params.get('tab') === 'history' ? 'history' : params.get('tab') === 'blocklist' ? 'blocklist' : 'queue'
  // Each list has filters of its own, so changing tab starts them afresh.
  const setTab = (t: Tab) => t !== tab && setParams(t === 'queue' ? {} : { tab: t })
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
      {tab === 'queue' ? <Queue /> : tab === 'history' ? <History /> : <Blocklist />}
    </>
  )
}
