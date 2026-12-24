import { contentConfig } from '../../contentConfig'

// The attach rules on the panel side (design note sections 4.7 and 4.10): a
// convenience only, so the dialog can say what is wrong before a TOTP code
// is spent. The hub checks every rule again and decides.

const MAX_ATTACH_SERVER = 256
const MAX_DNS_NAME = 253
const MAX_LABEL = 63

// profile.ValidName and configsrc.ValidSegment.
const PROFILE_NAME = /^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$/
// configsrc.ValidServerName.
const SERVER_NAME = /^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$/
const SEGMENT = /^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$/

export function isProfileName(s: unknown): s is string {
  return typeof s === 'string' && PROFILE_NAME.test(s)
}

export function isConfigSegment(s: unknown): s is string {
  return typeof s === 'string' && SEGMENT.test(s)
}

// isServerName checks the name of a config server saved on the parent.
export function isServerName(s: string): boolean {
  return SERVER_NAME.test(s)
}

// byteLength is the UTF-8 length the hub measures.
function byteLength(s: string): number {
  return new TextEncoder().encode(s).length
}

// printableAscii reports whether every character is in 0x21-0x7e.
function printableAscii(s: string): boolean {
  for (let i = 0; i < s.length; i++) {
    const c = s.charCodeAt(i)
    if (c < 0x21 || c > 0x7e) {
      return false
    }
  }
  return true
}

function allDigits(s: string): boolean {
  return /^[0-9]+$/.test(s)
}

// port = [1-9] *4[0-9], value 1..65535.
function validPort(p: string): boolean {
  return /^[1-9][0-9]{0,4}$/.test(p) && Number(p) <= 65535
}

// dec = "0" / [1-9][0-9]{0,2}, value <= 255.
function validDecOctet(p: string): boolean {
  return /^(0|[1-9][0-9]{0,2})$/.test(p) && Number(p) <= 255
}

function validIPv4(h: string): boolean {
  const parts = h.split('.')
  return parts.length === 4 && parts.every(validDecOctet)
}

// label = [a-z0-9] [ *61[a-z0-9-] [a-z0-9] ]
function validLabel(l: string): boolean {
  return l.length >= 1 && l.length <= MAX_LABEL && /^[a-z0-9]([a-z0-9-]*[a-z0-9])?$/.test(l)
}

// dnsname = label *( "." label ), at most 253 bytes, the last label not all
// digits.
function validDNSName(h: string): boolean {
  if (h.length < 1 || h.length > MAX_DNS_NAME) {
    return false
  }
  const labels = h.split('.')
  return labels.every(validLabel) && !allDigits(labels[labels.length - 1])
}

// path = *( "/" segment ), segment = 1*[A-Za-z0-9._-], not "." or "..".
function validAttachPath(p: string): boolean {
  if (p === '') {
    return true
  }
  if (!p.startsWith('/')) {
    return false
  }
  return p
    .slice(1)
    .split('/')
    .every((seg) => seg !== '' && seg !== '.' && seg !== '..' && /^[A-Za-z0-9._-]+$/.test(seg))
}

interface HostPort {
  host: string
  port: string
  hasPort: boolean
}

// splitHostPort splits at the port colon: after "[::1]", or the first colon
// of any other host (configsrc.splitHostPort).
function splitHostPort(authority: string): HostPort {
  if (authority.startsWith('[')) {
    const end = authority.indexOf(']')
    if (end < 0) {
      return { host: authority, port: '', hasPort: false }
    }
    const host = authority.slice(0, end + 1)
    const after = authority.slice(end + 1)
    if (after.startsWith(':')) {
      return { host, port: after.slice(1), hasPort: true }
    }
    return after !== '' ? { host: authority, port: '', hasPort: false } : { host, port: '', hasPort: false }
  }
  const colon = authority.indexOf(':')
  if (colon < 0) {
    return { host: authority, port: '', hasPort: false }
  }
  return { host: authority.slice(0, colon), port: authority.slice(colon + 1), hasPort: true }
}

function validAuthority(authority: string, https: boolean): boolean {
  const { host, port, hasPort } = splitHostPort(authority)
  if (hasPort && !validPort(port)) {
    return false
  }
  if (host === '[::1]') {
    return true
  }
  if (validIPv4(host)) {
    return https || host.startsWith('127.')
  }
  return https && validDNSName(host)
}

// validAttachServer is configsrc.ValidAttachServer: the strict attach
// grammar, then normalizeServer(s) === s.
//
//	server   = scheme "://" host [ ":" port ] path    ; at most 256 bytes
//	scheme   = "https" / "http"                         ; lower case exactly
//	host     = dnsname / ipv4 / "[::1]"                 ; http: only 127.x.x.x or [::1]
//	path     = *( "/" segment )                         ; no empty segment, no trailing "/"
export function validAttachServer(s: string): boolean {
  if (typeof s !== 'string' || byteLength(s) > MAX_ATTACH_SERVER) {
    return false
  }
  let rest: string
  let https: boolean
  if (s.startsWith('https://')) {
    rest = s.slice('https://'.length)
    https = true
  } else if (s.startsWith('http://')) {
    rest = s.slice('http://'.length)
    https = false
  } else {
    return false
  }
  const slash = rest.indexOf('/')
  const authority = slash < 0 ? rest : rest.slice(0, slash)
  const path = slash < 0 ? '' : rest.slice(slash)
  if (!validAuthority(authority, https) || !validAttachPath(path)) {
    return false
  }
  return normalizeServer(s) === s
}

// isLoopbackHostname is configsrc.isLoopbackHost on a host without brackets
// or port: localhost, *.localhost, 127.x.x.x and the IPv6 loopback forms the
// hub's address parser knows. The attach grammar admits only the numeric
// ones; this decides only which refusal text comes first.
function isLoopbackHostname(h: string): boolean {
  const host = h.toLowerCase()
  if (host === 'localhost' || host.endsWith('.localhost')) {
    return true
  }
  if (validIPv4(host)) {
    return host.startsWith('127.')
  }
  return host === '::1' || host === '0:0:0:0:0:0:0:1' || /^::ffff:127\.[0-9.]+$/.test(host)
}

// hostnameOf strips the brackets and the port from an authority.
function hostnameOf(authority: string): string {
  if (authority.startsWith('[')) {
    const end = authority.indexOf(']')
    return end < 0 ? authority : authority.slice(1, end)
  }
  const colon = authority.indexOf(':')
  return colon < 0 ? authority : authority.slice(0, colon)
}

// normalizeServer approximates configsrc.NormalizeServer for the order of the
// refusal texts: it returns the URL with its scheme in lower case and without
// a trailing slash, or null where the hub's parser refuses it (a '|', no
// scheme or host, user info, a query or fragment, a scheme other than https,
// plain http to a host that is not loopback, a port that is not a number).
// Every URL it lets through still meets validAttachServer, so where it is
// looser than the hub only the refusal text differs, never the verdict.
export function normalizeServer(raw: string): string | null {
  if (raw.includes('|') || raw.includes('?') || raw.includes('#')) {
    return null
  }
  const m = /^([A-Za-z][A-Za-z0-9+.-]*):\/\/(.*)$/s.exec(raw.trim())
  if (!m) {
    return null
  }
  const scheme = m[1].toLowerCase()
  const slash = m[2].indexOf('/')
  const authority = slash < 0 ? m[2] : m[2].slice(0, slash)
  const path = slash < 0 ? '' : m[2].slice(slash)
  if (authority === '' || authority.includes('@')) {
    return null
  }
  const { host, port, hasPort } = splitHostPort(authority)
  if (host === '' || (hasPort && port !== '' && !allDigits(port))) {
    return null
  }
  if (scheme !== 'https' && !(scheme === 'http' && isLoopbackHostname(hostnameOf(authority)))) {
    return null
  }
  return `${scheme}://${authority}${path.replace(/\/+$/, '')}`
}

// attachServerToSend is the server the dialog sends: what was typed, without
// the spaces around it. attachInputError checks this same string.
export function attachServerToSend(typed: string): string {
  return typed.trim()
}

export interface AttachInput {
  server: string
  app: string
  env: string
}

// serverInputError returns the text of the first rule the server URL breaks
// (the hub's attachServerError), or null.
export function serverInputError(server: string): string | null {
  const t = contentConfig.body
  if (byteLength(server) > MAX_ATTACH_SERVER) {
    return t.tooLong
  }
  if (!printableAscii(server)) {
    return t.notAscii
  }
  if (normalizeServer(server) === null) {
    return t.notHttps
  }
  return validAttachServer(server) ? null : t.grammar
}

// attachInputError checks an attach body in the hub's order (section 4.10,
// step 2 (a)-(f)) and returns the first failing fixed text, or null. The
// hub checks server exactly as it arrives (it trims nothing and refuses a
// space); the dialog sends it trimmed of surrounding spaces, so the trimmed
// string is what is checked here, by the same strict rule: a trailing slash
// or an upper-case scheme is refused, not normalized away. app and env are
// taken as typed.
export function attachInputError(input: AttachInput): string | null {
  const t = contentConfig.body
  const server = attachServerToSend(input.server)
  if (server === '' || input.app === '' || input.env === '') {
    return t.required
  }
  const refusal = serverInputError(server)
  if (refusal !== null) {
    return refusal
  }
  if (!isConfigSegment(input.app) || !isConfigSegment(input.env)) {
    return t.segment
  }
  return null
}
