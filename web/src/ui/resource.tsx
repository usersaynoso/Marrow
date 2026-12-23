// A schema-driven manager for configuration tables (tiles, lists, indexers,
// clients, storage...). One definition gives the table, the add/edit drawer
// and delete. Fields marked `config` live in the row's encrypted config.

import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Pencil, Plus, Trash2 } from 'lucide-react'
import { useEffect, useState, type ReactNode } from 'react'

import { api, errorMessage } from '@/lib/api'

import { Button, Empty, ErrorNote, Field, IconButton, Input, Panel, Select, Spinner, Textarea, Toggle } from './kit'
import { Advanced, Drawer, Modal } from './overlay'
import { notify } from './toast'

export type Row = { id: number; config?: Record<string, unknown> } & Record<string, unknown>
export type Values = Record<string, unknown>
export type Option = { value: string | number; label: string }

export type FieldDef = {
  key: string
  label: string
  type?: 'text' | 'password' | 'number' | 'select' | 'toggle' | 'textarea' | 'url'
  options?: Option[] | ((v: Values) => Option[])
  hint?: ReactNode | ((v: Values) => ReactNode)
  placeholder?: string
  config?: boolean
  advanced?: boolean
  required?: boolean
  default?: unknown
  showIf?: (v: Values) => boolean
  /** A blank number field is sent as null rather than 0. */
  nullable?: boolean
}

export type Column<T extends Row> = { label: string; render: (row: T) => ReactNode; className?: string }

export type ResourceDef<T extends Row> = {
  path: string // e.g. /import-lists
  queryKey: string
  noun: string // "list", "indexer"
  fields: FieldDef[]
  columns: Column<T>[]
  empty: ReactNode
  emptyTitle?: string
  readOnly?: boolean
  rowActions?: (row: T, refresh: () => void) => ReactNode
  /** Extra controls in the drawer footer, e.g. a Test button. */
  drawerActions?: (values: Values, id: number | null) => ReactNode
  addLabel?: string
  /** Presets shown before the form when adding, e.g. kinds of indexer. */
  beforeSave?: (values: Values) => string | null
  header?: ReactNode
  /** Called as the form changes, for forms whose fields depend on a value. */
  onValues?: (values: Values) => void
}

function toValues(fields: FieldDef[], row?: Row): Values {
  const v: Values = {}
  for (const f of fields) {
    const src = f.config ? row?.config?.[f.key] : row?.[f.key]
    v[f.key] = src ?? f.default ?? (f.type === 'toggle' ? false : '')
  }
  return v
}

function toBody(fields: FieldDef[], v: Values): Values {
  const body: Values = {}
  const config: Values = {}
  let hasConfig = false
  for (const f of fields) {
    if (f.showIf && !f.showIf(v)) continue
    let val = v[f.key]
    if (f.type === 'number') val = val === '' || val === null ? (f.nullable ? null : 0) : Number(val)
    if (f.config) {
      hasConfig = true
      config[f.key] = val
    } else body[f.key] = val
  }
  if (hasConfig) body.config = config
  return body
}

export function FieldInput({ f, values, set }: { f: FieldDef; values: Values; set: (k: string, v: unknown) => void }) {
  const val = values[f.key]
  const hint = typeof f.hint === 'function' ? f.hint(values) : f.hint
  if (f.type === 'toggle') {
    return <Toggle checked={!!val} onChange={(on) => set(f.key, on)} label={f.label} description={typeof hint === 'string' ? hint : undefined} />
  }
  const options = typeof f.options === 'function' ? f.options(values) : f.options
  return (
    <Field label={f.label} hint={hint}>
      {f.type === 'select' ? (
        <Select value={String(val ?? '')} onChange={(e) => set(f.key, e.target.value)}>
          {options?.map((o) => (
            <option key={o.value} value={o.value}>
              {o.label}
            </option>
          ))}
        </Select>
      ) : f.type === 'textarea' ? (
        <Textarea value={String(val ?? '')} placeholder={f.placeholder} onChange={(e) => set(f.key, e.target.value)} spellCheck={false} />
      ) : (
        <Input
          type={f.type === 'password' ? 'password' : f.type === 'number' ? 'number' : 'text'}
          inputMode={f.type === 'url' ? 'url' : undefined}
          autoComplete={f.type === 'password' ? 'new-password' : 'off'}
          value={String(val ?? '')}
          placeholder={f.placeholder}
          required={f.required}
          onChange={(e) => set(f.key, e.target.value)}
        />
      )}
    </Field>
  )
}

export function ResourceManager<T extends Row>({ def }: { def: ResourceDef<T> }) {
  const qc = useQueryClient()
  const q = useQuery({ queryKey: [def.queryKey], queryFn: () => api.get<T[]>(def.path) })
  const [editing, setEditing] = useState<T | 'new' | null>(null)
  const [deleting, setDeleting] = useState<T | null>(null)
  const [values, setValues] = useState<Values>({})
  const [error, setError] = useState<string | null>(null)
  const refresh = () => void qc.invalidateQueries({ queryKey: [def.queryKey] })

  // Opening the drawer loads the row. Fields that appear later (a Cardigann
  // definition's own settings) are filled in without touching what was typed.
  useEffect(() => {
    if (editing) {
      setValues(toValues(def.fields, editing === 'new' ? undefined : editing))
      setError(null)
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [editing])
  const fieldKeys = def.fields.map((f) => f.key).join(',')
  useEffect(() => {
    if (!editing) return
    const fresh = toValues(def.fields, editing === 'new' ? undefined : editing)
    setValues((cur) => {
      const missing = Object.keys(fresh).filter((k) => !(k in cur))
      return missing.length ? { ...Object.fromEntries(missing.map((k) => [k, fresh[k]])), ...cur } : cur
    })
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [fieldKeys])
  useEffect(() => {
    if (editing) def.onValues?.(values)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [values, editing])

  const save = useMutation({
    mutationFn: () => {
      const body = toBody(def.fields, values)
      return editing && editing !== 'new' ? api.put<T>(`${def.path}/${editing.id}`, body) : api.post<T>(def.path, body)
    },
    onSuccess: () => {
      notify.success(`${def.noun[0].toUpperCase()}${def.noun.slice(1)} saved`)
      setEditing(null)
      refresh()
    },
    onError: (e) => setError(errorMessage(e)),
  })
  const remove = useMutation({
    mutationFn: (row: T) => api.del(`${def.path}/${row.id}`),
    onSuccess: () => {
      setDeleting(null)
      refresh()
    },
    onError: (e) => notify.error(errorMessage(e)),
  })

  const set = (k: string, v: unknown) => setValues((cur) => ({ ...cur, [k]: v }))
  const visible = def.fields.filter((f) => !f.showIf || f.showIf(values))
  const basic = visible.filter((f) => !f.advanced)
  const advanced = visible.filter((f) => f.advanced)
  const submit = () => {
    const missing = visible.find((f) => f.required && (values[f.key] === '' || values[f.key] == null))
    if (missing) return setError(`${missing.label} is required`)
    const problem = def.beforeSave?.(values)
    if (problem) return setError(problem)
    setError(null)
    save.mutate()
  }

  return (
    <div>
      {(def.header || !def.readOnly) && (
        <div className="mb-3 flex flex-wrap items-center justify-between gap-3">
          <div className="min-w-0 text-[13px] text-muted">{def.header}</div>
          {!def.readOnly && (
            <Button variant="primary" size="sm" icon={<Plus />} onClick={() => setEditing('new')}>
              {def.addLabel ?? `Add ${def.noun}`}
            </Button>
          )}
        </div>
      )}
      {q.isLoading ? (
        <div className="flex justify-center p-8">
          <Spinner />
        </div>
      ) : q.error ? (
        <ErrorNote>{errorMessage(q.error)}</ErrorNote>
      ) : !q.data?.length ? (
        <Panel>
          <Empty title={def.emptyTitle ?? `No ${def.noun}s yet`}>{def.empty}</Empty>
        </Panel>
      ) : (
        <Panel className="overflow-x-auto">
          <table className="data">
            <thead>
              <tr>
                {def.columns.map((c) => (
                  <th key={c.label}>{c.label}</th>
                ))}
                <th />
              </tr>
            </thead>
            <tbody>
              {q.data.map((row) => (
                <tr key={row.id}>
                  {def.columns.map((c) => (
                    <td key={c.label} className={c.className}>
                      {c.render(row)}
                    </td>
                  ))}
                  <td>
                    <div className="flex items-center justify-end gap-1">
                      {def.rowActions?.(row, refresh)}
                      {!def.readOnly && (
                        <>
                          <IconButton label={`Edit ${def.noun}`} onClick={() => setEditing(row)}>
                            <Pencil />
                          </IconButton>
                          <IconButton label={`Delete ${def.noun}`} onClick={() => setDeleting(row)}>
                            <Trash2 />
                          </IconButton>
                        </>
                      )}
                    </div>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </Panel>
      )}

      <Drawer
        open={editing !== null}
        onClose={() => setEditing(null)}
        title={editing === 'new' ? `Add ${def.noun}` : `Edit ${def.noun}`}
        footer={
          <>
            {def.drawerActions?.(toBody(def.fields, values), editing && editing !== 'new' ? editing.id : null)}
            <Button variant="quiet" onClick={() => setEditing(null)}>
              Cancel
            </Button>
            <Button variant="primary" loading={save.isPending} onClick={submit}>
              Save
            </Button>
          </>
        }
      >
        <form
          className="flex flex-col gap-4"
          onSubmit={(e) => {
            e.preventDefault()
            submit()
          }}
        >
          {basic.map((f) => (
            <FieldInput key={f.key} f={f} values={values} set={set} />
          ))}
          {advanced.length > 0 && (
            <Advanced>
              <div className="flex flex-col gap-4">
                {advanced.map((f) => (
                  <FieldInput key={f.key} f={f} values={values} set={set} />
                ))}
              </div>
            </Advanced>
          )}
          <ErrorNote>{error}</ErrorNote>
          <button type="submit" hidden />
        </form>
      </Drawer>

      <Modal
        open={deleting !== null}
        onClose={() => setDeleting(null)}
        title={`Delete this ${def.noun}?`}
        footer={
          <>
            <Button variant="quiet" onClick={() => setDeleting(null)}>
              Keep it
            </Button>
            <Button variant="danger" loading={remove.isPending} onClick={() => deleting && remove.mutate(deleting)}>
              Delete
            </Button>
          </>
        }
      >
        <p className="text-sm text-muted">{String(deleting?.name ?? deleting?.title ?? '')} will be removed. This cannot be undone.</p>
      </Modal>
    </div>
  )
}
