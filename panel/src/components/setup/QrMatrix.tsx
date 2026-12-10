import { Alert } from '@mui/material'
import type { SetupQr } from '../../api/types'
import { contentSetup } from '../../contentSetup'

// QUIET_ZONE is the light border a reader needs around the symbol, in
// modules; the hub sends the matrix without it.
const QUIET_ZONE = 4
// MIN_WIDTH is the smallest drawn width in CSS pixels; each module gets a
// whole number of pixels, so the drawn width is a multiple of the side.
const MIN_WIDTH = 240
// A QR code is dark on light whatever the page theme: readers expect it.
const LIGHT = '#ffffff'
const DARK = '#000000'

// MAX_SIZE is the side of the largest QR version (40).
const MAX_SIZE = 177

function validMatrix(qr: SetupQr): boolean {
  if (!Number.isInteger(qr.size) || qr.size < 21 || qr.size > MAX_SIZE || !Array.isArray(qr.rows) || qr.rows.length !== qr.size) {
    return false
  }
  return qr.rows.every((row) => typeof row === 'string' && row.length === qr.size && /^[01]+$/.test(row))
}

// darkPath draws each run of dark modules of a row as one rectangle,
// offset by the quiet zone.
function darkPath(rows: readonly string[]): string {
  const parts: string[] = []
  rows.forEach((row, y) => {
    for (const run of row.matchAll(/1+/g)) {
      parts.push(`M${run.index + QUIET_ZONE} ${y + QUIET_ZONE}h${run[0].length}v1h-${run[0].length}z`)
    }
  })
  return parts.join('')
}

// QrMatrix draws the hub's QR module matrix as an inline SVG: no image
// route, no package, nothing a cache keeps apart from the page.
export function QrMatrix({ qr }: { qr: SetupQr }) {
  if (!validMatrix(qr)) {
    return <Alert severity="warning">{contentSetup.verify.qrUnreadable}</Alert>
  }
  const side = qr.size + 2 * QUIET_ZONE
  const width = side * Math.ceil(MIN_WIDTH / side)
  return (
    <svg
      role="img"
      aria-label={contentSetup.verify.qrLabel}
      viewBox={`0 0 ${side} ${side}`}
      width={width}
      height={width}
      shapeRendering="crispEdges"
      style={{ display: 'block', margin: '0 auto', maxWidth: '100%', height: 'auto' }}
    >
      <rect x={0} y={0} width={side} height={side} fill={LIGHT} />
      <path d={darkPath(qr.rows)} fill={DARK} />
    </svg>
  )
}
