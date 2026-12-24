import { mkdtempSync, openSync, closeSync, ftruncateSync, rmSync, writeSync } from 'node:fs'
import { createServer, type Server } from 'node:http'
import type { AddressInfo } from 'node:net'
import { tmpdir } from 'node:os'
import { join } from 'node:path'

const PIECE = 16 * 1024

type Torrent = { hash: string; name: string; film: Buffer; have: boolean[]; gone: boolean }

/**
 * Stands in for qBittorrent: it answers the parts of its Web API that Marrow
 * uses, and "downloads" as much of a film as a test tells it to, leaving the
 * rest of the file as zeros, as the real one does.
 */
export class FakeQbittorrent {
  readonly dir = mkdtempSync(join(tmpdir(), 'marrow-e2e-torrents-'))
  private torrents = new Map<string, Torrent>()
  private server: Server
  constructor() {
    this.server = createServer((req, res) => {
      const url = new URL(req.url!, 'http://x')
      const action = url.pathname.replace('/api/v2/', '')
      const json = (v: unknown) => res.setHeader('Content-Type', 'application/json').end(JSON.stringify(v))
      const one = this.torrents.get(url.searchParams.get('hash') ?? '')
      if (action === 'auth/login') return res.end('Ok.')
      if (action === 'app/version') return res.end('v5.0.0')
      if (action === 'app/preferences') return json({ save_path: this.dir })
      if (action === 'torrents/info') {
        const only = url.searchParams.get('hashes')
        return json([...this.torrents.values()].filter((t) => !t.gone && (!only || only === t.hash)).map((t) => ({ hash: t.hash, name: t.name, state: 'downloading', progress: this.progress(t), size: t.film.length, dlspeed: 1000, eta: 60, seq_dl: true, f_l_piece_prio: true, save_path: this.dir, content_path: join(this.dir, t.name) })))
      }
      if (action === 'torrents/files' && one) return json([{ index: 0, name: one.name, size: one.film.length, progress: this.progress(one), priority: 1 }])
      if (action === 'torrents/properties' && one) return json({ piece_size: PIECE })
      if (action === 'torrents/pieceStates' && one) return json(one.have.map((h) => (h ? 2 : 0)))
      res.end('Ok.')
    })
  }
  private progress = (t: Torrent) => t.have.filter(Boolean).length / t.have.length

  async start() {
    await new Promise<void>((r) => this.server.listen(0, '127.0.0.1', r))
    return `http://127.0.0.1:${(this.server.address() as AddressInfo).port}`
  }
  stop() {
    this.server.closeAllConnections()
    this.server.close()
    rmSync(this.dir, { recursive: true, force: true })
  }
  add(hash: string, name: string, film: Buffer) {
    this.torrents.set(hash, { hash, name, film, gone: false, have: Array(Math.ceil(film.length / PIECE)).fill(false) })
  }
  /** Downloads the pieces between two shares of the film. */
  arrive(hash: string, from: number, to: number) {
    const t = this.torrents.get(hash)!
    const fd = openSync(join(this.dir, t.name), from === 0 ? 'w' : 'r+')
    ftruncateSync(fd, t.film.length)
    for (let i = Math.floor(from * t.have.length); i < Math.floor(to * t.have.length); i++) {
      writeSync(fd, t.film.subarray(i * PIECE, (i + 1) * PIECE), 0, null, i * PIECE)
      t.have[i] = true
    }
    closeSync(fd)
  }
  cancel(hash: string) {
    this.torrents.get(hash)!.gone = true
  }
}
