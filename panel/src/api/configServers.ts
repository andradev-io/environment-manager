// The config servers saved on the parent: a name for a server URL, offered
// by the attach dialog. No call here carries an API key, reaches a config
// server or tells a machine anything; the machines only ever see the URL an
// attach sends.

import { request } from './http'

export interface SavedServer {
  name: string
  url: string
  default: boolean
}

export interface SavedServersResponse {
  servers: SavedServer[]
}

export interface SaveServerRequest {
  url: string
  // Left out, the hub keeps the default as it is.
  default?: boolean
}

function serverPath(name: string): string {
  return `/api/v1/config-servers/${encodeURIComponent(name)}`
}

export async function fetchConfigServers(signal?: AbortSignal): Promise<SavedServersResponse> {
  return request<SavedServersResponse>('/api/v1/config-servers', { signal })
}

// saveConfigServer creates or changes a saved server; with create the hub
// refuses a name that is taken (409).
export async function saveConfigServer(name: string, body: SaveServerRequest, create: boolean, signal?: AbortSignal): Promise<{ ok: boolean }> {
  return request<{ ok: boolean }>(`${serverPath(name)}${create ? '?create=1' : ''}`, { method: 'PUT', body, signal })
}

export async function deleteConfigServer(name: string, signal?: AbortSignal): Promise<{ ok: boolean }> {
  return request<{ ok: boolean }>(serverPath(name), { method: 'DELETE', signal })
}
