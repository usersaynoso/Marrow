// Starts the Marrow binary on a fresh data folder for the end-to-end tests,
// and removes the folder when the tests finish.
import { spawn } from 'node:child_process'
import { existsSync, mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const port = process.argv[2] || '7399'
const bin = resolve(dirname(fileURLToPath(import.meta.url)), '../../bin/marrow')
if (!existsSync(bin)) {
  console.error(`No binary at ${bin}. Run "make all" first.`)
  process.exit(1)
}
const data = mkdtempSync(join(tmpdir(), 'marrow-e2e-'))
// watch.spec.ts puts downloads straight into the queue, so it needs to find the database.
const auth = resolve(dirname(fileURLToPath(import.meta.url)), '.auth')
mkdirSync(auth, { recursive: true })
writeFileSync(join(auth, 'data-dir'), data)
const child = spawn(bin, [], { stdio: 'inherit', env: { ...process.env, MARROW_DATA_DIR: data, MARROW_ADDR: `127.0.0.1:${port}`, MARROW_LOG_LEVEL: 'warn', MARROW_SETUP_TOKEN: '', MARROW_MASTER_KEY: '', MARROW_MASTER_KEY_FILE: '', MARROW_KEYRING: '' } })
let done = false
const stop = () => {
  if (done) return
  done = true
  child.kill('SIGTERM')
  setTimeout(() => child.kill('SIGKILL'), 4000).unref()
}
process.on('SIGTERM', stop)
process.on('SIGINT', stop)
child.on('exit', (code) => {
  rmSync(data, { recursive: true, force: true })
  process.exit(done ? 0 : (code ?? 1))
})
