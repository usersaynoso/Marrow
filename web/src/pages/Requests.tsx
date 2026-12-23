import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Check, Inbox, Plus, Trash2, X } from 'lucide-react'
import { useState } from 'react'
import { Link } from 'react-router'

import { api, errorMessage } from '@/lib/api'
import { fmtAgo } from '@/lib/format'
import { useMe } from '@/lib/session'
import type { MediaRequest } from '@/lib/types'
import { Badge, Button, Empty, ErrorNote, Field, IconButton, Input, PageHeader, Panel, Pill, Spinner } from '@/ui/kit'
import { Poster } from '@/ui/media'
import { Modal } from '@/ui/overlay'
import { notify } from '@/ui/toast'

type Quota = { limit: number; days: number; used: number; remaining: number; auto_approve: boolean }

const tone = { pending: 'warn', approved: 'accent', available: 'good', denied: 'bad', failed: 'bad' } as const
const label = { pending: 'Waiting for approval', approved: 'Approved', available: 'Available', denied: 'Denied', failed: 'Failed' } as const

export function Requests() {
  const { can, account } = useMe()
  const qc = useQueryClient()
  const editor = can('editor')
  const [filter, setFilter] = useState<'all' | 'pending' | 'mine'>(editor ? 'pending' : 'all')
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

  const all = q.data ?? []
  const pending = all.filter((r) => r.status === 'pending')
  const rows = filter === 'pending' ? pending : filter === 'mine' ? all.filter((r) => r.user_id === account?.id) : all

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
      {editor && all.length > 0 && (
        <div className="mb-5 flex flex-wrap gap-2">
          <Pill active={filter === 'pending'} onClick={() => setFilter('pending')}>
            Needs a decision{pending.length > 0 ? ` (${pending.length})` : ''}
          </Pill>
          <Pill active={filter === 'all'} onClick={() => setFilter('all')}>
            All
          </Pill>
          <Pill active={filter === 'mine'} onClick={() => setFilter('mine')}>
            Mine
          </Pill>
        </div>
      )}
      {q.isLoading ? (
        <div className="flex justify-center p-16">
          <Spinner className="size-7" />
        </div>
      ) : q.error ? (
        <ErrorNote>{errorMessage(q.error)}</ErrorNote>
      ) : rows.length === 0 ? (
        <Empty icon={<Inbox />} title={filter === 'pending' ? 'Nothing waiting' : 'No requests yet'}>
          {filter === 'pending' ? 'Every request has been dealt with.' : 'Requests appear here with their progress.'}
        </Empty>
      ) : (
        <Panel className="divide-y divide-line">
          {rows.map((r) => (
            <div key={r.id} className="flex items-center gap-4 p-3.5">
              <Poster src={r.poster_url} title={r.title} type={r.media_type} className="w-12 shrink-0 rounded-lg" />
              <div className="min-w-0 flex-1">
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
