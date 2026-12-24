import { useQuery } from '@tanstack/react-query'
import { ArrowLeft, ExternalLink, RotateCw } from 'lucide-react'
import { useState } from 'react'
import { Link, useParams } from 'react-router'

import { api } from '@/lib/api'
import type { Tile } from '@/lib/types'
import { Button, Empty, IconButton, Spinner } from '@/ui/kit'
import { PageTitle } from '@/ui/title'

/**
 * An embedded service tab. The frame gets the whole content area and no glass
 * is layered over it: stacked glass over a live page costs frames and hides
 * the thing the user came for.
 */
export function PortalTab() {
  const id = Number(useParams().id)
  const tiles = useQuery({ queryKey: ['portal'], queryFn: () => api.get<Tile[]>('/portal') })
  const [nonce, setNonce] = useState(0)
  const tile = tiles.data?.find((t) => t.id === id)
  if (tiles.isLoading) {
    return (
      <div className="flex h-full items-center justify-center">
        <Spinner className="size-7" />
      </div>
    )
  }
  if (!tile) return <Empty title="Tile not found" action={<Button to="/">Back to home</Button>} />
  const mixed = window.location.protocol === 'https:' && tile.url.startsWith('http://')
  return (
    <div className="flex h-full flex-col gap-2">
      <PageTitle title={tile.title} />
      <div className="flex items-center gap-2 px-1">
        <Link to="/" aria-label="Back to home" className="inline-flex size-9 items-center justify-center rounded-full text-muted hover:bg-ink/8 hover:text-ink">
          <ArrowLeft className="size-[18px]" />
        </Link>
        <p className="min-w-0 flex-1 truncate text-sm font-semibold">{tile.title}</p>
        <IconButton label="Reload" onClick={() => setNonce((n) => n + 1)}>
          <RotateCw />
        </IconButton>
        <a href={tile.url} target="_blank" rel="noreferrer noopener" aria-label="Open in a new tab" className="inline-flex size-9 items-center justify-center rounded-full text-muted hover:bg-ink/8 hover:text-ink">
          <ExternalLink className="size-[18px]" />
        </a>
      </div>
      {mixed ? (
        <Empty title="This service cannot be embedded here" action={<Button onClick={() => window.open(tile.url, '_blank', 'noopener')}>Open in a new tab</Button>}>
          Marrow is open over HTTPS but {tile.title} is plain HTTP, and browsers refuse to mix the two. Open it in its own tab, or give it an HTTPS address.
        </Empty>
      ) : (
        <iframe
          key={nonce}
          src={tile.url}
          title={tile.title}
          className="min-h-0 w-full flex-1 rounded-2xl border border-line bg-white"
          sandbox="allow-forms allow-modals allow-popups allow-popups-to-escape-sandbox allow-same-origin allow-scripts allow-downloads"
          allow="fullscreen; picture-in-picture; clipboard-write"
          referrerPolicy="no-referrer"
        />
      )}
      <p className="px-1 text-xs text-muted">Blank frame? Some services forbid being embedded. Use the new-tab button, or switch off embedding for this tile in Settings.</p>
    </div>
  )
}
