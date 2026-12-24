import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Ban, Trash2 } from 'lucide-react'
import { useCallback, useState } from 'react'

import { api, errorMessage } from '@/lib/api'
import { useMe } from '@/lib/session'
import { Button, Empty, ErrorNote, IconButton, Panel, Spinner } from '@/ui/kit'
import { Modal } from '@/ui/overlay'
import { notify } from '@/ui/toast'
import { Ago, FilterBox, ItemLink, PickBox, useFilters, usePicked } from './ActivityParts'

type Blocked = { id: number; media_item_id: number | null; release_title: string; reason: string; created_at: number; item_title: string | null }

// The most the server lists at once.
const MOST = 1000

export function Blocklist() {
  const qc = useQueryClient()
  const { can } = useMe()
  const { get, set } = useFilters()
  const text = get('q')
  const q = useQuery({ queryKey: ['blocklist', text], queryFn: () => api.get<Blocked[]>(`/blocklist?q=${encodeURIComponent(text)}`), placeholderData: keepPreviousData })
  const rows = q.data ?? []
  const picked = usePicked(rows)
  const [clearing, setClearing] = useState(false)
  const closeClear = useCallback(() => setClearing(false), [])
  const refresh = () => {
    void qc.invalidateQueries({ queryKey: ['blocklist'] })
    void qc.invalidateQueries({ queryKey: ['history'] })
  }
  const allow = useMutation({
    mutationFn: (ids: number[]) => api.post<{ allowed: number }>('/blocklist/allow', { ids }),
    onSuccess: (r) => {
      notify.success(r.allowed === 1 ? '1 release allowed again' : `${r.allowed} releases allowed again`)
      picked.clear()
      refresh()
    },
    onError: (e) => notify.error(errorMessage(e)),
  })
  const clear = useMutation({
    mutationFn: () => api.del('/blocklist'),
    onSuccess: () => (setClearing(false), notify.success('Blocklist cleared'), refresh()),
    onError: (e) => notify.error(errorMessage(e)),
  })
  if (q.isLoading) return <Spinner />
  if (q.error && !q.data) return <ErrorNote>{errorMessage(q.error)}</ErrorNote>
  if (!rows.length && !text)
    return (
      <Panel>
        <Empty icon={<Ban />} title="Nothing is blocked">
          Releases that fail, stall or turn out to be fakes land here so they are never grabbed twice, along with any you block yourself.
        </Empty>
      </Panel>
    )
  const n = picked.rows.length
  return (
    <>
      <div className="mb-4 flex flex-wrap items-center gap-3">
        <FilterBox label="Filter by title or release" value={text} onChange={(v) => set({ q: v })} />
        <div className="ml-auto flex flex-wrap items-center gap-2">
          {n > 0 && (
            <Button size="sm" loading={allow.isPending} onClick={() => allow.mutate(picked.rows.map((b) => b.id))}>
              Allow {n} again
            </Button>
          )}
          {can('admin') && (
            <Button variant="quiet" size="sm" onClick={() => setClearing(true)}>
              Clear all
            </Button>
          )}
        </div>
      </div>
      {rows.length === 0 ? (
        <Panel>
          <Empty icon={<Ban />} title="Nothing matches">
            No blocked release fits that text.
          </Empty>
        </Panel>
      ) : (
        <Panel className="overflow-x-auto">
          <table className="data">
            <thead>
              <tr>
                <th className="w-10">
                  <PickBox label="Select all" checked={picked.all} some={n > 0} onChange={picked.toggleAll} />
                </th>
                <th>When</th>
                <th>Title</th>
                <th>Release</th>
                <th>
                  <span className="sr-only">Actions</span>
                </th>
              </tr>
            </thead>
            <tbody>
              {rows.map((b) => (
                <tr key={b.id}>
                  <td>
                    <PickBox label={`Select ${b.release_title}`} checked={picked.has(b.id)} onChange={() => picked.toggle(b.id)} />
                  </td>
                  <td className="whitespace-nowrap text-muted">
                    <Ago at={b.created_at} />
                  </td>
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
                    <IconButton label="Allow this release again" disabled={allow.isPending} onClick={() => allow.mutate([b.id])}>
                      <Trash2 />
                    </IconButton>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </Panel>
      )}
      {rows.length >= MOST && <p className="mt-3 text-[13px] text-muted">These are the latest {MOST}. Filter to find older ones.</p>}
      <Modal
        open={clearing}
        onClose={closeClear}
        title="Clear the whole blocklist?"
        footer={
          <>
            <Button variant="quiet" onClick={closeClear}>
              Cancel
            </Button>
            <Button variant="danger" loading={clear.isPending} onClick={() => clear.mutate()}>
              Clear all
            </Button>
          </>
        }
      >
        <p className="text-sm text-muted">
          Marrow may grab any of these releases again, including the ones that failed or were fakes.{text && ' Everything goes, not only what the filter shows.'} This cannot be undone.
        </p>
      </Modal>
    </>
  )
}
