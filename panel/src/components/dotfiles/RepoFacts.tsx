import { Fragment } from 'react'
import { Box, Typography } from '@mui/material'
import { contentPhaseE } from '../../contentPhaseE'

// RepoFacts shows a dotfiles repository's git state as label/value rows:
// from the inventory's detail or from a status or pull answer. Behind and
// ahead compare with the remote-tracking branch as of the last fetch (no
// fetch runs on the machine), and say so.
export interface RepoFactsData {
  branch?: unknown
  head?: unknown
  upstream?: unknown
  ahead?: unknown
  behind?: unknown
  dirty?: unknown
}

function text(v: unknown): string {
  return typeof v === 'string' ? v : ''
}

function count(v: unknown): number | undefined {
  return typeof v === 'number' && Number.isFinite(v) && v >= 0 ? v : undefined
}

export function RepoFacts({ repo, extra = [] }: { repo: RepoFactsData; extra?: [string, string][] }) {
  const s = contentPhaseE.summary
  const rows: [string, string][] = []
  // A field the answer left out gets no row; an empty one says so.
  const branch = text(repo.branch)
  if (branch) {
    rows.push([s.branch, branch])
  }
  if (typeof repo.upstream === 'string') {
    rows.push([s.upstream, repo.upstream || s.noUpstream])
  }
  if (typeof repo.head === 'string') {
    rows.push([s.head, repo.head || s.noHead])
  }
  const behind = count(repo.behind)
  const ahead = count(repo.ahead)
  if (behind !== undefined || ahead !== undefined) {
    rows.push([s.behindAhead, s.behindAheadValue(behind ?? 0, ahead ?? 0)])
  }
  const dirty = count(repo.dirty)
  if (dirty !== undefined) {
    rows.push([s.localChanges, s.localChangesValue(dirty)])
  }
  rows.push(...extra)

  return (
    <Box sx={{ display: 'grid', gridTemplateColumns: 'auto 1fr', columnGap: 2, rowGap: 0.5 }}>
      {rows.map(([label, value]) => (
        <Fragment key={label}>
          <Typography variant="body2" color="text.secondary">{label}</Typography>
          <Typography variant="body2" sx={{ fontFamily: '"JetBrains Mono", monospace', wordBreak: 'break-all' }}>{value}</Typography>
        </Fragment>
      ))}
    </Box>
  )
}
