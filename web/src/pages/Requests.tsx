import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Check, CheckCheck, Inbox, Plus, Trash2, X } from 'lucide-react'
import { useState } from 'react'
import { Link } from 'react-router'

import { api, ApiError, errorMessage } from '@/lib/api'
import { fmtAgo } from '@/lib/format'
import { useMe } from '@/lib/session'
import type { MediaRequest } from '@/lib/types'
import { Badge, Button, Checkbox, Empty, ErrorNote, Field, IconButton, Input, PageHeader, Panel, Pill, Spinner } from '@/ui/kit'
import { Poster } from '@/ui/media'
import { Modal } from '@/ui/overlay'
import { notify } from '@/ui/toast'

type Quota = { limit: number; days: number; used: number; remaining: number; auto_approve: boolean }

const tone = { pending: 'warn', approved: 'accent', available: 'good', denied: 'bad', failed: 'bad' } as const
const states = ['pending', 'approved', 'available', 'denied', 'failed'] as const
const pillName = { pending: 'Needs a decision', approved: 'Approved', available: 'Available', denied: 'Denied', failed: 'Failed' } as const
const label = { pending: 'Waiting for approval', approved: 'Approved', available: 'Available', denied: 'Denied', failed: 'Failed' } as const

export function Requests() {
  const { can, account } = useMe()
  const qc = useQueryClient()
  const editor = can('editor')
  const [filter, setFilter] = useState<'all' | MediaRequest['status']>(editor ? 'pending' : 'all')
  const [mine, setMine] = useState(false)
  const [approving, setApproving] = useState(false)
  const q = useQuery({ queryKey: ['requests'], queryFn: () => api.get<MediaRequest[]>('/requests') })
  const quota = useQuery({ queryKey: ['quota'], queryFn: () => api.get<Quota>('/requests/quota') })
  const [denying, setDenying] = useState<MediaRequest | null>(null)
  const [note, setNote] = useState('')
  const refresh = () => {
    void qc.invalidateQueries({ queryKey: ['requests'] })
    void qc.invalidateQueries({ queryKey: ['quota'] })
  }
  const act = useMutation({
    mutationFn: ({ id, op, body }: { id: number; op: 'approve' | 'deny' | 'delete'; body?: unknown }) => (op === 'delete' ? api.del(`/requests/${id}`) : api.post(`/requests/${id}/${op}`, body)),
    onSuccess: () => {
      setDenying(null)
      setNote('')
      refresh()
    },
    onError: (e) => notify.error(errorMessage(e)),
  })

  const everyone = q.data ?? []
  const all = mine ? everyone.filter((r) => r.user_id === account?.id) : everyone
  const count = (s: MediaRequest['status']) => all.filter((r) => r.status === s).length
  const pending = all.filter((r) => r.status === 'pending')
  const rows = filter === 'all' ? all : all.filter((r) => r.status === filter)

  // One at a time, each looked up and added in turn. A title that cannot be
  // added is passed over; anything else, such as TMDB being away, would fail
  // for every one after it, so it stops there and leaves the rest waiting.
  const approveAll = useMutation({
    mutationFn: async (list: MediaRequest[]) => {
      let done = 0
      const failed: string[] = []
      for (const r of list) {
        try {
          await api.post(`/requests/${r.id}/approve`)
          done++
        } catch (e) {
          if (!(e instanceof ApiError) || (e.status !== 404 && e.status !== 409)) return { done, failed, stopped: `${r.title}: ${errorMessage(e)}` }
          failed.push(r.title)
        }
      }
      return { done, failed, stopped: '' }
    },
    onSuccess: ({ done, failed, stopped }) => {
      if (done > 0) notify.success(done === 1 ? '1 request approved' : `${done} requests approved`)
      if (stopped) notify.error('Stopped before the end', stopped)
      if (failed.length > 0) notify.error(failed.length === 1 ? '1 request could not be approved' : `${failed.length} requests could not be approved`, failed.slice(0, 3).join(', '))
    },
    onSettled: () => (setApproving(false), refresh()),
  })

  return (
    <div>
      <PageHeader
        title="Requests"
        subtitle={
          quota.data &&
          (quota.data.limit > 0
            ? `You have ${quota.data.remaining} of ${quota.data.limit} requests left for this ${quota.data.days === 7 ? 'week' : `${quota.data.days} days`}.`
            : editor
              ? 'Approve what people have asked for.'
              : 'Ask for a film or series and it will be added once approved.')
        }
        actions={
          <Button variant="primary" icon={<Plus />} to="/discover">
            {editor ? 'Add something' : 'New request'}
          </Button>
        }
      />
      {everyone.length > 0 && (
        <div className="mb-5 flex flex-wrap items-center gap-2" role="group" aria-label="Show requests that are">
          {states
            .filter((s) => count(s) > 0 || s === filter || (editor && s === 'pending'))
            .map((s) => (
              <Pill key={s} active={filter === s} onClick={() => setFilter(s)}>
                {editor || s !== 'pending' ? pillName[s] : 'Waiting'}
                {count(s) > 0 ? ` (${count(s)})` : ''}
              </Pill>
            ))}
          <Pill active={filter === 'all'} onClick={() => setFilter('all')}>
            All ({all.length})
          </Pill>
          {editor && (
            <div className="ml-auto flex flex-wrap items-center gap-3">
              <Checkbox checked={mine} onChange={setMine} label="Only mine" />
              {filter === 'pending' && pending.length > 1 && (
                <Button size="sm" icon={<CheckCheck />} onClick={() => setApproving(true)}>
                  Approve all {pending.length}
                </Button>
              )}
            </div>
          )}
        </div>
      )}
      {q.isLoading ? (
        <div className="flex justify-center p-16">
          <Spinner className="size-7" />
        </div>
      ) : q.error ? (
        <ErrorNote>{errorMessage(q.error)}</ErrorNote>
      ) : rows.length === 0 ? (
        <Empty icon={<Inbox />} title={filter === 'pending' ? 'Nothing waiting' : filter === 'all' ? 'No requests yet' : `No requests are ${filter}`}>
          {filter === 'pending' ? 'Every request has been dealt with.' : 'Requests appear here with their progress.'}
        </Empty>
      ) : (
        <Panel className="divide-y divide-line">
          {rows.map((r) => (
            <div key={r.id} className="flex flex-wrap items-center gap-x-4 gap-y-2.5 p-3.5">
              <Poster src={r.poster_url} title={r.title} type={r.media_type} className="w-12 shrink-0 rounded-lg" />
              <div className="min-w-[60%] flex-1 sm:min-w-0">
                <p className="truncate text-sm font-semibold">
                  {r.media_item_id ? (
                    <Link to={`/library/${r.media_item_id}`} className="hover:underline">
                      {r.title}
                    </Link>
                  ) : (
                    r.title
                  )}
                  {r.year > 0 && <span className="font-normal text-muted"> ({r.year})</span>}
                </p>
                <p className="truncate text-xs text-muted">
                  {r.media_type === 'tv' ? (r.seasons.length ? `Season${r.seasons.length > 1 ? 's' : ''} ${r.seasons.join(', ')}` : 'Whole series') : 'Film'} · {r.requested_by} · {fmtAgo(r.created_at)}
                </p>
                {r.note && <p className="mt-1 text-xs text-muted">Note: {r.note}</p>}
              </div>
              <Badge tone={tone[r.status]}>{label[r.status]}</Badge>
              <div className="flex shrink-0 items-center gap-1">
                {editor && r.status === 'pending' && (
                  <>
                    <Button size="sm" variant="primary" icon={<Check />} loading={act.isPending && act.variables?.id === r.id && act.variables.op === 'approve'} onClick={() => act.mutate({ id: r.id, op: 'approve' })}>
                      Approve
                    </Button>
                    <Button size="sm" variant="glass" icon={<X />} onClick={() => setDenying(r)}>
                      Deny
                    </Button>
                  </>
                )}
                {editor && (r.status === 'failed' || r.status === 'denied') && (
                  <Button size="sm" variant="glass" onClick={() => act.mutate({ id: r.id, op: 'approve' })}>
                    Approve anyway
                  </Button>
                )}
                {(editor || (r.user_id === account?.id && r.status === 'pending')) && (
                  <IconButton label={editor ? 'Remove request' : 'Withdraw request'} onClick={() => act.mutate({ id: r.id, op: 'delete' })}>
                    <Trash2 />
                  </IconButton>
                )}
              </div>
            </div>
          ))}
        </Panel>
      )}
      <Modal
        open={approving}
        onClose={() => setApproving(false)}
        title={`Approve ${pending.length} requests?`}
        footer={
          <>
            <Button variant="quiet" onClick={() => setApproving(false)}>
              Cancel
            </Button>
            <Button variant="primary" loading={approveAll.isPending} onClick={() => approveAll.mutate(pending)}>
              Approve all
            </Button>
          </>
        }
      >
        <p className="mb-3 text-sm text-muted">Each one is added to the library and searched for straight away.</p>
        <ul className="flex max-h-60 flex-col gap-1 overflow-y-auto text-sm">
          {pending.map((r) => (
            <li key={r.id} className="truncate">
              {r.title}
              {r.year > 0 && <span className="text-muted"> ({r.year})</span>}
              <span className="text-muted"> · {r.requested_by}</span>
            </li>
          ))}
        </ul>
      </Modal>
      <Modal
        open={!!denying}
        onClose={() => setDenying(null)}
        title={`Deny ${denying?.title ?? ''}?`}
        footer={
          <>
            <Button variant="quiet" onClick={() => setDenying(null)}>
              Cancel
            </Button>
            <Button variant="danger" loading={act.isPending} onClick={() => denying && act.mutate({ id: denying.id, op: 'deny', body: { note } })}>
              Deny request
            </Button>
          </>
        }
      >
        <Field label="Reason" hint={`Optional. ${denying?.requested_by ?? 'The requester'} will see this.`}>
          <Input value={note} onChange={(e) => setNote(e.target.value)} data-autofocus />
        </Field>
      </Modal>
    </div>
  )
}
