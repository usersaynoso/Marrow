import { useQuery } from '@tanstack/react-query'

import { api } from '@/lib/api'
import { Empty, Panel, Spinner } from '@/ui/kit'

import { fmtDateTime } from './util'

type Entry = { id: number; actor: string; action: string; target: string; details: string; ip: string; created_at: number }

export function Audit() {
  const q = useQuery({ queryKey: ['audit'], queryFn: () => api.get<Entry[]>('/audit?limit=200') })
  if (q.isLoading) {
    return (
      <div className="flex justify-center p-8">
        <Spinner />
      </div>
    )
  }
  if (!q.data?.length) return <Empty title="Nothing recorded yet" />
  return (
    <Panel className="overflow-x-auto">
      <table className="data">
        <thead>
          <tr>
            <th>When</th>
            <th>Who</th>
            <th>Action</th>
            <th>Target</th>
            <th>Details</th>
            <th>From</th>
          </tr>
        </thead>
        <tbody>
          {q.data.map((e) => (
            <tr key={e.id}>
              <td className="whitespace-nowrap text-muted">{fmtDateTime(e.created_at)}</td>
              <td className="font-medium">{e.actor || 'system'}</td>
              <td className="font-mono text-xs">{e.action}</td>
              <td>{e.target}</td>
              <td className="max-w-xs truncate font-mono text-xs text-muted" title={e.details}>
                {e.details === '{}' ? '' : e.details}
              </td>
              <td className="font-mono text-xs text-muted">{e.ip}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </Panel>
  )
}
