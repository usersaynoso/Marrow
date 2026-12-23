// Storage: where the library lives (this server's disks, a bucket, a NAS),
// the folders inside it, how files are named, the media servers to tell, and
// the trash.

import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { ChevronRight, CornerLeftUp, Folder, FolderOpen, HardDrive, Pencil, PlugZap, Plus, RotateCcw, Trash2 } from 'lucide-react'
import { useEffect, useState } from 'react'

import { api, errorMessage } from '@/lib/api'
import { fmtBytes, fmtDateTime, fmtIn } from '@/lib/format'
import { useMe } from '@/lib/session'
import { Badge, Button, Empty, ErrorNote, Field, IconButton, Input, Note, Panel, Section, Select, Spinner, Toggle, cx } from '@/ui/kit'
import { Advanced, Drawer, Modal } from '@/ui/overlay'
import { ResourceManager, type ResourceDef, type Row, type Values } from '@/ui/resource'
import { notify } from '@/ui/toast'

function TestButton({ path, body }: { path: string; body: Values }) {
  const test = useMutation({
    mutationFn: () => api.post<{ message?: string }>(path, body),
    onSuccess: (d) => notify.success('It works', d?.message),
    onError: (e) => notify.error('That did not work', errorMessage(e)),
  })
  return (
    <Button variant="glass" icon={<PlugZap />} loading={test.isPending} onClick={() => test.mutate()} className="mr-auto">
      Test
    </Button>
  )
}

// ---------------------------------------------------------------- backends

type Backend = Row & { name: string; kind: string; enabled: boolean; remote: boolean; metered: boolean }

const kindNames: Record<string, string> = { local: "This server's disks", s3: 'S3-compatible bucket', sftp: 'SFTP server', webdav: 'WebDAV share' }
const kindIs = (...kinds: string[]) => (v: Values) => kinds.includes(String(v.kind))
const remoteKinds = ['s3', 'sftp', 'webdav']

const backendDef: ResourceDef<Backend> = {
  path: '/storage-backends',
  queryKey: 'storage-backends',
  noun: 'storage',
  addLabel: 'Add remote storage',
  empty: '',
  fields: [
    { key: 'name', label: 'Name', required: true },
    {
      key: 'kind',
      label: 'Type',
      type: 'select',
      default: 's3',
      options: (v) => (v.kind === 'local' ? [{ value: 'local', label: kindNames.local }] : remoteKinds.map((k) => ({ value: k, label: kindNames[k] }))),
      hint: (v) => (v.kind === 's3' ? 'Amazon S3, Backblaze B2, Cloudflare R2, Wasabi, MinIO and anything else that speaks the S3 API.' : v.kind === 'local' ? 'Add the folders themselves under Library folders below.' : undefined),
    },
    { key: 'endpoint', label: 'Endpoint', type: 'url', config: true, showIf: kindIs('s3'), placeholder: 'https://s3.eu-central-003.backblazeb2.com', hint: 'Leave blank for Amazon S3 itself.' },
    { key: 'region', label: 'Region', config: true, showIf: kindIs('s3'), placeholder: 'eu-west-2', hint: 'Cloudflare R2 uses "auto".' },
    { key: 'bucket', label: 'Bucket', config: true, required: true, showIf: kindIs('s3') },
    { key: 'access_key_id', label: 'Access key ID', config: true, showIf: kindIs('s3') },
    { key: 'secret_access_key', label: 'Secret access key', type: 'password', config: true, showIf: kindIs('s3') },
    { key: 'host', label: 'Host', config: true, required: true, showIf: kindIs('sftp'), placeholder: 'nas.local' },
    { key: 'port', label: 'Port', type: 'number', config: true, default: 22, showIf: kindIs('sftp') },
    { key: 'url', label: 'Address', type: 'url', config: true, required: true, showIf: kindIs('webdav'), placeholder: 'https://nas.local/remote.php/dav/files/me' },
    { key: 'username', label: 'Username', config: true, showIf: kindIs('sftp', 'webdav') },
    { key: 'password', label: 'Password', type: 'password', config: true, showIf: kindIs('sftp', 'webdav') },
    { key: 'private_key', label: 'Private key', type: 'textarea', config: true, showIf: kindIs('sftp'), hint: 'Instead of a password: paste an OpenSSH private key.' },
    { key: 'passphrase', label: 'Key passphrase', type: 'password', config: true, showIf: kindIs('sftp') },
    { key: 'base_path', label: 'Folder on the server', config: true, showIf: kindIs('sftp'), placeholder: '/volume1/media', hint: 'Marrow stays inside this folder.' },
    {
      key: 'encrypt',
      label: 'Encrypt files before upload',
      type: 'toggle',
      config: true,
      showIf: kindIs(...remoteKinds),
      hint: 'Files are encrypted with a key derived from Marrow\'s master key, so the provider cannot read them. Neither can a media server, or you without that key: back it up. File names are not hidden. This cannot be changed once the storage holds files.',
    },
    { key: 'enabled', label: 'Enabled', type: 'toggle', default: true },
    { key: 'prefix', label: 'Prefix', config: true, advanced: true, showIf: kindIs('s3'), hint: 'Keep everything under this path in the bucket.' },
    { key: 'path_style', label: 'Path-style addresses', type: 'toggle', config: true, advanced: true, showIf: kindIs('s3'), hint: 'Needed by MinIO and some self-hosted servers.' },
    { key: 'host_key', label: 'Host key fingerprint', config: true, advanced: true, showIf: kindIs('sftp'), placeholder: 'SHA256:...', hint: "Leave blank and Marrow remembers the server's key the first time it connects, then refuses any other." },
  ],
  drawerActions: (body, id) => (body.kind === 'local' ? null : <TestButton path="/storage-backends/test" body={{ id, kind: body.kind, config: body.config }} />),
  columns: [
    {
      label: 'Name',
      render: (r) => (
        <span className="flex items-center gap-2 font-medium">
          <HardDrive className="size-4 text-muted" />
          {r.name}
        </span>
      ),
    },
    { label: 'Type', render: (r) => kindNames[r.kind] ?? r.kind },
    {
      label: 'Notes',
      render: (r) => (
        <span className="flex flex-wrap gap-1.5">
          {!!r.config?.encrypt && <Badge tone="accent">Encrypted</Badge>}
          {r.metered && <Badge tone="warn">May charge for downloads</Badge>}
        </span>
      ),
    },
    { label: 'State', render: (r) => <Badge tone={r.enabled ? 'good' : 'neutral'}>{r.enabled ? 'On' : 'Off'}</Badge> },
  ],
}

// ------------------------------------------------------------ root folders

type Root = { id: number; storage_backend_id: number; path: string; media_type: 'movie' | 'tv'; naming_preset: string; naming_template: string; backend_name: string; backend_kind: string; example: string; titles: number; free_bytes?: number; total_bytes?: number; missing?: boolean }
type NamingPreset = { id: string; label: string; note: string; movie: string; tv: string; movie_example: string; tv_example: string }
type Naming = { presets: NamingPreset[]; tokens: { token: string; note: string; tv_only: boolean }[]; default: string }
type Browse = { path: string; parent: string; at_root: boolean; folders: { name: string; path: string }[] }

function FolderPicker({ backend, start, onPick, onClose }: { backend: number; start: string; onPick: (p: string) => void; onClose: () => void }) {
  const [path, setPath] = useState(start)
  const q = useQuery({ queryKey: ['browse', backend, path], queryFn: () => api.get<Browse>(`/storage-backends/${backend}/browse?path=${encodeURIComponent(path)}`), retry: false })
  const d = q.data
  return (
    <Modal
      open
      onClose={onClose}
      title="Choose a folder"
      footer={
        <>
          <Button variant="quiet" onClick={onClose}>
            Cancel
          </Button>
          <Button variant="primary" disabled={!d} onClick={() => d && (onPick(d.path), onClose())}>
            Use this folder
          </Button>
        </>
      }
    >
      <p className="mb-3 flex items-center gap-2 font-mono text-xs">
        <FolderOpen className="size-4 shrink-0 text-accent" />
        <span className="truncate">{d?.path || (q.isLoading ? '...' : '/')}</span>
      </p>
      {q.error ? (
        <div className="flex flex-col gap-3">
          <ErrorNote>{errorMessage(q.error)}</ErrorNote>
          <div>
            <Button size="sm" onClick={() => setPath('')}>
              Start again from the top
            </Button>
          </div>
        </div>
      ) : (
        <Panel className="max-h-80 divide-y divide-line overflow-y-auto">
          {d && !d.at_root && (
            <button type="button" className="flex w-full items-center gap-2.5 px-3 py-2 text-left text-[13px] hover:bg-white/5" onClick={() => setPath(d.parent || '/')}>
              <CornerLeftUp className="size-4 text-muted" /> Up a level
            </button>
          )}
          {d?.folders.map((f) => (
            <button key={f.path} type="button" className="flex w-full items-center gap-2.5 px-3 py-2 text-left text-[13px] hover:bg-white/5" onClick={() => setPath(f.path)}>
              <Folder className="size-4 text-muted" />
              <span className="min-w-0 flex-1 truncate">{f.name}</span>
              <ChevronRight className="size-4 text-muted" />
            </button>
          ))}
          {d && d.folders.length === 0 && <p className="px-3 py-4 text-[13px] text-muted">No folders in here.</p>}
          {q.isLoading && (
            <div className="p-4">
              <Spinner />
            </div>
          )}
        </Panel>
      )}
    </Modal>
  )
}

const blankRoot = { storage_backend_id: 0, path: '', media_type: 'movie' as 'movie' | 'tv', naming_preset: '', naming_template: '' }

function RootDrawer({ editing, backends, naming, onClose }: { editing: Root | 'new' | null; backends: Backend[]; naming?: Naming; onClose: () => void }) {
  const qc = useQueryClient()
  const [v, setV] = useState(blankRoot)
  const [error, setError] = useState<string | null>(null)
  const [picking, setPicking] = useState(false)
  const [preview, setPreview] = useState<{ example?: string; error?: string }>({})
  useEffect(() => {
    if (!editing) return
    setError(null)
    setV(editing === 'new' ? { ...blankRoot, storage_backend_id: backends[0]?.id ?? 0, naming_preset: naming?.default ?? '' } : { storage_backend_id: editing.storage_backend_id, path: editing.path, media_type: editing.media_type, naming_preset: editing.naming_preset, naming_template: editing.naming_template })
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [editing])
  // The example follows the template as it is typed.
  useEffect(() => {
    if (!editing) return
    const t = setTimeout(() => {
      api
        .post<{ example?: string; error?: string }>('/naming/preview', { preset: v.naming_preset, template: v.naming_template, media_type: v.media_type })
        .then(setPreview)
        .catch(() => setPreview({}))
    }, 250)
    return () => clearTimeout(t)
  }, [editing, v.naming_preset, v.naming_template, v.media_type])
  const save = useMutation({
    mutationFn: () => (editing && editing !== 'new' ? api.put(`/root-folders/${editing.id}`, v) : api.post('/root-folders', v)),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ['root-folders'] })
      void qc.invalidateQueries({ queryKey: ['library-options'] })
      notify.success('Folder saved')
      onClose()
    },
    onError: (e) => setError(errorMessage(e)),
  })
  const backend = backends.find((b) => b.id === v.storage_backend_id)
  const local = backend?.kind === 'local'
  const preset = naming?.presets.find((p) => p.id === v.naming_preset)
  const tv = v.media_type === 'tv'
  const insert = (token: string) => setV((cur) => ({ ...cur, naming_template: (cur.naming_template || (tv ? preset?.tv : preset?.movie) || '') + token }))
  return (
    <>
      <Drawer
        open={!!editing}
        onClose={onClose}
        title={editing === 'new' ? 'Add a library folder' : 'Edit library folder'}
        description="A folder Marrow files finished downloads into, and how it names them."
        footer={
          <>
            <Button variant="quiet" onClick={onClose}>
              Cancel
            </Button>
            <Button variant="primary" loading={save.isPending} onClick={() => save.mutate()}>
              Save
            </Button>
          </>
        }
      >
        <div className="flex flex-col gap-4">
          {error && <ErrorNote>{error}</ErrorNote>}
          <Field label="Holds">
            <Select value={v.media_type} onChange={(e) => setV({ ...v, media_type: e.target.value as 'movie' | 'tv' })}>
              <option value="movie">Films</option>
              <option value="tv">Series</option>
            </Select>
          </Field>
          <Field label="Stored on">
            <Select value={v.storage_backend_id} onChange={(e) => setV({ ...v, storage_backend_id: Number(e.target.value), path: '' })}>
              {backends.map((b) => (
                <option key={b.id} value={b.id}>
                  {b.name}
                </option>
              ))}
            </Select>
          </Field>
          <Field label="Folder" hint={local ? 'The full path as Marrow sees it. It is created if it does not exist.' : 'A path inside the storage, such as Films.'}>
            <div className="flex gap-2">
              <Input className="flex-1 font-mono" value={v.path} placeholder={local ? '/mnt/media/Films' : tv ? 'Series' : 'Films'} onChange={(e) => setV({ ...v, path: e.target.value })} />
              <Button icon={<FolderOpen />} disabled={!backend} onClick={() => setPicking(true)}>
                Browse
              </Button>
            </div>
          </Field>
          {backend?.metered && <Note tone="warn">This provider may charge for downloads. Playing a file from it in Marrow counts as one.</Note>}
          <Field label="File naming" hint={preset?.note}>
            <Select value={v.naming_preset} onChange={(e) => setV({ ...v, naming_preset: e.target.value, naming_template: '' })}>
              {naming?.presets.map((p) => (
                <option key={p.id} value={p.id}>
                  {p.label}
                </option>
              ))}
            </Select>
          </Field>
          <div className="rounded-xl border border-line bg-white/[0.03] p-3">
            <p className="text-xs text-muted">A file would be saved as</p>
            <p className={cx('mt-1 break-all font-mono text-xs', preview.error && 'text-bad')}>{preview.error ?? preview.example ?? '...'}</p>
          </div>
          <Advanced label="Custom naming" defaultOpen={!!v.naming_template}>
            <div className="flex flex-col gap-3">
              <Field label="Template" hint="Folders are separated with a slash. Leave blank to use the preset above. The file extension is added for you.">
                <Input className="font-mono" value={v.naming_template} placeholder={tv ? preset?.tv : preset?.movie} onChange={(e) => setV({ ...v, naming_template: e.target.value })} />
              </Field>
              <div className="flex flex-wrap gap-1.5">
                {naming?.tokens
                  .filter((t) => tv || !t.tv_only)
                  .map((t) => (
                    <button key={t.token} type="button" title={t.note} onClick={() => insert(t.token)} className="rounded-md border border-line px-1.5 py-0.5 font-mono text-[11px] text-muted hover:border-accent hover:text-ink">
                      {t.token}
                    </button>
                  ))}
              </div>
            </div>
          </Advanced>
        </div>
      </Drawer>
      {picking && backend && <FolderPicker backend={backend.id} start={v.path} onPick={(p) => setV((cur) => ({ ...cur, path: p }))} onClose={() => setPicking(false)} />}
    </>
  )
}

function RootFolders() {
  const qc = useQueryClient()
  const roots = useQuery({ queryKey: ['root-folders'], queryFn: () => api.get<Root[]>('/root-folders') })
  const backends = useQuery({ queryKey: ['storage-backends'], queryFn: () => api.get<Backend[]>('/storage-backends') })
  const naming = useQuery({ queryKey: ['naming'], queryFn: () => api.get<Naming>('/naming'), staleTime: Infinity })
  const [editing, setEditing] = useState<Root | 'new' | null>(null)
  const [deleting, setDeleting] = useState<Root | null>(null)
  const del = useMutation({
    mutationFn: () => api.del(`/root-folders/${deleting!.id}`),
    onSuccess: () => (setDeleting(null), void qc.invalidateQueries({ queryKey: ['root-folders'] }), void qc.invalidateQueries({ queryKey: ['library-options'] })),
    onError: (e) => notify.error(errorMessage(e)),
  })
  if (roots.isLoading) return <Spinner />
  if (roots.error) return <ErrorNote>{errorMessage(roots.error)}</ErrorNote>
  const add = (
    <Button variant="primary" icon={<Plus />} onClick={() => setEditing('new')}>
      Add a folder
    </Button>
  )
  return (
    <>
      {roots.data?.length ? (
        <>
          <Panel className="overflow-x-auto">
            <table className="data">
              <thead>
                <tr>
                  <th>Folder</th>
                  <th>Holds</th>
                  <th>Stored on</th>
                  <th>Named like</th>
                  <th>Space</th>
                  <th />
                </tr>
              </thead>
              <tbody>
                {roots.data.map((r) => (
                  <tr key={r.id}>
                    <td className="w-full min-w-64 font-mono text-xs break-all">
                      {r.path}
                      {r.missing && (
                        <Badge tone="bad" className="ml-2">
                          Not found
                        </Badge>
                      )}
                    </td>
                    <td className="whitespace-nowrap">
                      {r.media_type === 'tv' ? 'Series' : 'Films'} <span className="text-muted">· {r.titles}</span>
                    </td>
                    <td className="whitespace-nowrap">{r.backend_name}</td>
                    <td className="max-w-[13rem] truncate font-mono text-xs text-muted" title={r.example}>
                      {r.example}
                    </td>
                    <td className="whitespace-nowrap text-muted">{r.free_bytes != null ? `${fmtBytes(r.free_bytes)} free of ${fmtBytes(r.total_bytes)}` : ''}</td>
                    <td className="whitespace-nowrap text-right">
                      <IconButton label="Edit folder" onClick={() => setEditing(r)}>
                        <Pencil />
                      </IconButton>
                      <IconButton label="Remove folder" onClick={() => setDeleting(r)}>
                        <Trash2 />
                      </IconButton>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </Panel>
          <div className="mt-3">{add}</div>
        </>
      ) : (
        <Panel>
          <Empty icon={<Folder />} title="No library folders yet" action={add}>
            Marrow needs at least one folder for films and one for series before it can file anything away.
          </Empty>
        </Panel>
      )}
      <RootDrawer editing={editing} backends={backends.data ?? []} naming={naming.data} onClose={() => setEditing(null)} />
      <Modal
        open={!!deleting}
        onClose={() => setDeleting(null)}
        title="Remove this folder?"
        footer={
          <>
            <Button variant="quiet" onClick={() => setDeleting(null)}>
              Cancel
            </Button>
            <Button variant="danger" loading={del.isPending} onClick={() => del.mutate()}>
              Remove
            </Button>
          </>
        }
      >
        <p className="text-[13px] text-muted">
          Marrow stops using <span className="font-mono text-ink">{deleting?.path}</span>. Nothing in the folder is deleted.
        </p>
      </Modal>
    </>
  )
}

// ------------------------------------------------------------ rename files

type RenamePlan = { count: number; sample: { media_item_id: number; title: string; from: string; to: string }[] }
type RenameResult = { renamed: number; failed: { from: string; error: string }[] }

// The part of two paths that differs, so a long folder path does not hide the change.
function tail(path: string, other: string) {
  const a = path.split('/')
  const b = other.split('/')
  let i = 0
  while (i < a.length - 1 && i < b.length - 1 && a[i] === b[i]) i++
  return a.slice(i).join('/')
}

function RenameFiles() {
  const qc = useQueryClient()
  const [open, setOpen] = useState(false)
  const [result, setResult] = useState<RenameResult | null>(null)
  const plan = useQuery({ queryKey: ['rename-plan'], queryFn: () => api.get<RenamePlan>('/library/rename'), enabled: open, gcTime: 0 })
  const run = useMutation({
    mutationFn: () => api.post<RenameResult>('/library/rename', { root: 0 }),
    onSuccess: (r) => {
      setResult(r)
      void qc.invalidateQueries({ queryKey: ['rename-plan'] })
      if (r.failed.length === 0) notify.success(r.renamed === 1 ? '1 file renamed' : `${r.renamed} files renamed`)
    },
    onError: (e) => notify.error('Could not rename the files', errorMessage(e)),
  })
  const close = () => (setOpen(false), setResult(null))
  const n = plan.data?.count ?? 0
  return (
    <>
      <Panel className="flex flex-wrap items-center justify-between gap-3 p-5">
        <div className="min-w-0">
          <div className="text-sm font-medium">Rename files to match</div>
          <p className="mt-1 text-[13px] text-muted">New downloads are always named by each folder's scheme. This renames the files already in the library to match, after a scheme has changed.</p>
        </div>
        <Button onClick={() => setOpen(true)}>Check file names</Button>
      </Panel>
      <Modal
        open={open}
        onClose={close}
        wide
        title="Rename files to match the naming scheme"
        footer={
          result ? (
            <Button variant="primary" onClick={close}>
              Done
            </Button>
          ) : (
            <>
              <Button variant="quiet" onClick={close}>
                Cancel
              </Button>
              <Button variant="primary" disabled={n === 0} loading={run.isPending} onClick={() => run.mutate()}>
                {n === 1 ? 'Rename 1 file' : `Rename ${n} files`}
              </Button>
            </>
          )
        }
      >
        {result ? (
          <div className="space-y-3 text-sm">
            <p>{result.renamed === 1 ? '1 file was renamed.' : `${result.renamed} files were renamed.`}</p>
            {result.failed.length > 0 && (
              <>
                <Note tone="warn">{result.failed.length === 1 ? '1 file was left as it was.' : `${result.failed.length} files were left as they were.`}</Note>
                <ul className="max-h-64 space-y-2 overflow-y-auto text-[13px]">
                  {result.failed.map((f) => (
                    <li key={f.from}>
                      <div className="break-all font-mono">{f.from}</div>
                      <div className="text-muted">{f.error}</div>
                    </li>
                  ))}
                </ul>
              </>
            )}
          </div>
        ) : plan.isLoading ? (
          <Spinner />
        ) : plan.error ? (
          <ErrorNote>{errorMessage(plan.error)}</ErrorNote>
        ) : n === 0 ? (
          <p className="text-sm text-muted">Every file in the library is already named as its folder's scheme would name it.</p>
        ) : (
          <div className="space-y-3 text-sm">
            <p>
              {n === 1 ? '1 file is' : `${n} files are`} not named as the scheme would name {n === 1 ? 'it' : 'them'}. Subtitles beside a file are renamed with it, and folders left empty are removed. Nothing is ever overwritten.
            </p>
            <ul className="max-h-72 space-y-3 overflow-y-auto text-[13px]">
              {plan.data!.sample.map((r) => (
                <li key={r.from}>
                  <div className="break-all font-mono text-muted line-through">{tail(r.from, r.to)}</div>
                  <div className="break-all font-mono">{tail(r.to, r.from)}</div>
                </li>
              ))}
            </ul>
            {n > plan.data!.sample.length && <p className="text-[13px] text-muted">And {n - plan.data!.sample.length} more.</p>}
          </div>
        )}
      </Modal>
    </>
  )
}

export function StorageSettings() {
  return (
    <div>
      <Section title="Library folders" description="Where films and series are kept, and how their files are named.">
        <RootFolders />
        <div className="mt-4">
          <RenameFiles />
        </div>
      </Section>
      <Section title="Storage" description="This server's disks are always available. Add a bucket, an SFTP server or a WebDAV share to keep part of the library elsewhere.">
        <ResourceManager def={backendDef} />
      </Section>
    </div>
  )
}

// ------------------------------------------------------------ media servers

type MediaServer = Row & { name: string; kind: string; enabled: boolean }
const serverNames: Record<string, string> = { plex: 'Plex', jellyfin: 'Jellyfin', emby: 'Emby' }

const serverDef: ResourceDef<MediaServer> = {
  path: '/media-servers',
  queryKey: 'media-servers',
  noun: 'media server',
  emptyTitle: 'No media servers yet',
  empty: 'Add Plex, Jellyfin or Emby and Marrow tells it to rescan a folder the moment a file lands there, and links each title to its page on the server.',
  fields: [
    { key: 'name', label: 'Name', required: true },
    { key: 'kind', label: 'Type', type: 'select', default: 'plex', options: Object.entries(serverNames).map(([value, label]) => ({ value, label })) },
    { key: 'url', label: 'Address', type: 'url', config: true, required: true, hint: (v) => (v.kind === 'plex' ? 'e.g. http://localhost:32400' : 'e.g. http://localhost:8096') },
    { key: 'token', label: 'Token or API key', type: 'password', config: true, required: true, hint: (v) => (v.kind === 'plex' ? 'Your X-Plex-Token.' : 'An API key made under Dashboard > API Keys.') },
    { key: 'enabled', label: 'Enabled', type: 'toggle', default: true },
    { key: 'public_url', label: 'Address for links', type: 'url', config: true, advanced: true, hint: 'The address people open the server at, when it differs from the one above.' },
    { key: 'path_from', label: 'Library path as Marrow sees it', config: true, advanced: true, placeholder: '/mnt/media', hint: 'Only when the server sees the library somewhere else, as with Docker.' },
    { key: 'path_to', label: 'The same folder as the server sees it', config: true, advanced: true, placeholder: '/data' },
  ],
  drawerActions: (body, id) => <TestButton path="/media-servers/test" body={{ id, kind: body.kind, config: body.config }} />,
  columns: [
    { label: 'Name', render: (r) => <span className="font-medium">{r.name}</span> },
    { label: 'Type', render: (r) => serverNames[r.kind] ?? r.kind },
    { label: 'State', render: (r) => <Badge tone={r.enabled ? 'good' : 'neutral'}>{r.enabled ? 'On' : 'Off'}</Badge> },
  ],
}

export function MediaServers() {
  return (
    <div>
      <Section title="Media servers" description="Files only a media server can decode are handed to it: Marrow links straight to the title there.">
        <ResourceManager def={serverDef} />
      </Section>
    </div>
  )
}

// -------------------------------------------------------------------- trash

type TrashEntry = { id: number; backend_name: string; media_item_id: number; item_exists: boolean; title: string; original_key: string; size_bytes: number; reason: string; trashed_at: number; expires_at: number }
const reasonNames: Record<string, string> = { deleted: 'Deleted', upgraded: 'Replaced by a better copy', removed: 'Title removed' }

function TrashDays() {
  const qc = useQueryClient()
  const q = useQuery({ queryKey: ['settings', 'files'], queryFn: () => api.get<{ trash_days: number; unmonitor_deleted: boolean }>('/settings/files') })
  const [days, setDays] = useState('')
  const [unmonitor, setUnmonitor] = useState(false)
  useEffect(() => {
    if (q.data) (setDays(String(q.data.trash_days)), setUnmonitor(q.data.unmonitor_deleted))
  }, [q.data])
  const save = useMutation({
    mutationFn: () => api.put('/settings/files', { trash_days: Number(days), unmonitor_deleted: unmonitor }),
    onSuccess: () => (void qc.invalidateQueries({ queryKey: ['settings', 'files'] }), void qc.invalidateQueries({ queryKey: ['trash'] }), notify.success('Saved')),
    onError: (e) => notify.error(errorMessage(e)),
  })
  if (!q.data) return q.error ? <ErrorNote>{errorMessage(q.error)}</ErrorNote> : <Spinner />
  return (
    <Panel className="flex max-w-2xl flex-wrap items-end gap-3 p-5">
      <Field label="Keep deleted files for (days)" hint="0 deletes at once, with no way back." className="min-w-56 flex-1">
        <Input type="number" min={0} max={365} value={days} onChange={(e) => setDays(e.target.value)} />
      </Field>
      <div className="order-last w-full">
        <Toggle checked={unmonitor} onChange={setUnmonitor} label="Stop monitoring titles whose files I delete" description="Marrow checks every quarter of an hour that its files are still on disk. One deleted outside Marrow is normally fetched again; with this on, that film or episode is left alone instead." />
      </div>
      <Button variant="primary" loading={save.isPending} onClick={() => save.mutate()}>
        Save
      </Button>
    </Panel>
  )
}

export function Trash() {
  const qc = useQueryClient()
  const { can } = useMe()
  const admin = can('admin')
  const q = useQuery({ queryKey: ['trash'], queryFn: () => api.get<{ entries: TrashEntry[]; trash_days: number }>('/trash') })
  const [purging, setPurging] = useState<TrashEntry | 'all' | null>(null)
  const refresh = () => void qc.invalidateQueries({ queryKey: ['trash'] })
  const restore = useMutation({
    mutationFn: (id: number) => api.post(`/trash/${id}/restore`),
    onSuccess: () => (refresh(), void qc.invalidateQueries({ queryKey: ['item'] }), notify.success('Put back in the library')),
    onError: (e) => notify.error('Could not restore', errorMessage(e)),
  })
  const purge = useMutation({
    mutationFn: () => (purging === 'all' ? api.del('/trash') : api.del(`/trash/${(purging as TrashEntry).id}`)),
    onSuccess: () => (setPurging(null), refresh()),
    onError: (e) => (refresh(), notify.error(errorMessage(e))),
  })
  const entries = q.data?.entries ?? []
  const total = entries.reduce((n, e) => n + e.size_bytes, 0)
  return (
    <div>
      <Section
        title="Trash"
        description={q.data ? (q.data.trash_days > 0 ? `Deleted and replaced files wait here for ${q.data.trash_days} days before they are gone for good.` : 'Files are deleted at once: nothing waits here.') : undefined}
        actions={
          admin && entries.length > 0 ? (
            <Button variant="danger" icon={<Trash2 />} onClick={() => setPurging('all')}>
              Empty trash ({fmtBytes(total)})
            </Button>
          ) : undefined
        }
      >
        {q.isLoading ? (
          <Spinner />
        ) : q.error ? (
          <ErrorNote>{errorMessage(q.error)}</ErrorNote>
        ) : entries.length === 0 ? (
          <Panel>
            <Empty icon={<Trash2 />} title="The trash is empty" />
          </Panel>
        ) : (
          <Panel className="overflow-x-auto">
            <table className="data">
              <thead>
                <tr>
                  <th>File</th>
                  <th>Why</th>
                  <th>Size</th>
                  <th>Deleted</th>
                  <th />
                </tr>
              </thead>
              <tbody>
                {entries.map((e) => (
                  <tr key={e.id}>
                    <td className="max-w-[15rem]">
                      <p className="truncate font-medium">{e.title}</p>
                      <p className="truncate font-mono text-xs text-muted" title={e.original_key}>
                        {e.original_key}
                      </p>
                    </td>
                    <td className="whitespace-nowrap">{reasonNames[e.reason] ?? e.reason}</td>
                    <td className="whitespace-nowrap text-muted">{fmtBytes(e.size_bytes)}</td>
                    <td className="text-muted">
                      <p className="whitespace-nowrap">{fmtDateTime(e.trashed_at)}</p>
                      <p className="whitespace-nowrap text-xs">gone for good {fmtIn(e.expires_at)}</p>
                    </td>
                    <td className="whitespace-nowrap text-right">
                      <IconButton label={e.item_exists ? 'Put back' : 'The title is no longer in the library'} disabled={!e.item_exists || restore.isPending} onClick={() => restore.mutate(e.id)}>
                        <RotateCcw />
                      </IconButton>
                      {admin && (
                        <IconButton label="Delete for good" onClick={() => setPurging(e)}>
                          <Trash2 />
                        </IconButton>
                      )}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </Panel>
        )}
      </Section>
      {admin && (
        <Section title="How long files are kept">
          <TrashDays />
        </Section>
      )}
      <Modal
        open={!!purging}
        onClose={() => setPurging(null)}
        title={purging === 'all' ? 'Empty the trash?' : 'Delete this file for good?'}
        footer={
          <>
            <Button variant="quiet" onClick={() => setPurging(null)}>
              Cancel
            </Button>
            <Button variant="danger" loading={purge.isPending} onClick={() => purge.mutate()}>
              Delete for good
            </Button>
          </>
        }
      >
        <p className="text-[13px] text-muted">{purging === 'all' ? `${entries.length} files (${fmtBytes(total)}) will be deleted. This cannot be undone.` : 'This cannot be undone.'}</p>
      </Modal>
    </div>
  )
}
