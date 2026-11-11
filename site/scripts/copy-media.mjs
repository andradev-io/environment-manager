// The showcase GIFs/PNGs live in ../docs/showcase/media (the README uses them too). Copy them into public/media so
// Vite serves them in dev and ships them in the build. public/media is git-ignored.
import { cpSync, existsSync, mkdirSync, rmSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const here = dirname(fileURLToPath(import.meta.url))
const from = resolve(here, '../../docs/showcase/media')
const to = resolve(here, '../public/media')

if (!existsSync(from)) {
  console.error(`copy-media: ${from} not found`)
  process.exit(1)
}
rmSync(to, { recursive: true, force: true })
mkdirSync(to, { recursive: true })
cpSync(from, to, { recursive: true })
console.log(`copy-media: ${from} -> ${to}`)
