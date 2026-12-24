import type { InventoryConfig, Machine } from '../../api/types'

// Test fixtures shaped as the hub serves them (section 4.3): a Go nil slice
// arrives as null, omitempty fields are left out.

// A source the person set on the machine, fetched and cached.
export const localConfig: InventoryConfig = {
  type: 'config-server',
  server: 'https://config.example.com/tenant-a',
  app: 'billing',
  env: 'dev',
  setBy: 'local',
  keyState: 'stored',
  keyScope: 'server',
  lastOkAt: '2026-12-09T10:00:00Z',
  cachedAt: '2026-12-09T10:00:00Z',
  remoteCount: 3,
  remoteNames: ['API_URL', 'DB_HOST', 'TOKEN'],
}

// A source the parent attached, without a key for exactly its account: no
// cache or status fields at all.
export const parentMissingConfig: InventoryConfig = {
  type: 'config-server',
  server: 'https://cfg.example.org',
  app: 'shop',
  env: 'prod',
  setBy: 'parent',
  needsAccept: true,
  keyState: 'missing',
  remoteCount: 0,
  remoteNames: [],
  noCache: true,
}

// A source the parent attached, accepted, whose machine holds the key.
export const parentStoredConfig: InventoryConfig = {
  type: 'config-server',
  server: 'https://cfg.example.org',
  app: 'shop',
  env: 'prod',
  setBy: 'parent',
  keyState: 'stored',
  keyScope: 'app',
  lastOkAt: '2026-12-09T11:00:00Z',
  cachedAt: '2026-12-09T11:00:00Z',
  lastError: 'unauthorized',
  lastErrorAt: '2026-12-09T12:00:00Z',
  remoteCount: 700,
  remoteNames: ['A', 'B'],
  remoteNamesCut: true,
}

export const onlineMachine: Machine = {
  name: 'laptop',
  role: 'rw',
  caps: ['inventory', 'config'],
  enrolledAt: '2026-12-01T10:00:00Z',
  online: true,
  system: { os: 'linux', arch: 'amd64', hostname: 'laptop', envmgrVersion: '1.0.0-beta.13' },
}

export const attachAnswer = {
  changed: true,
  keyState: 'missing',
  needsAccept: true,
  source: { type: 'config-server', server: 'https://config.example.com', app: 'billing', env: 'dev', setBy: 'parent' },
}
