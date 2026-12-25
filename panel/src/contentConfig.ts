import { content } from './content'
import { TOTP_FAILURE_MESSAGE } from './api/http'
import { CONFIG_CAP } from './api/phaseG'
import type { ConfigErrorCode, ConfigFailure, ConfigVersionSupport } from './api/phaseG'
import type { ConfigKeyState, InventoryConfig } from './api/types'

// Every text of the config-server source views (admin panel phase G, G3).
// The machine's answers carry codes, states and names only; the panel
// explains them with these texts and never shows text the machine wrote.
//
// No text here holds a command line with a server in it (decision G3-17):
// every command names the profile, and a profile name that breaks the
// profile rule is shown as <profile>, so no copied command can carry a
// character a shell interprets.

const PROFILE_NAME = /^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$/

// commandProfile is the profile word of a printed command.
function commandProfile(profile: string): string {
  return PROFILE_NAME.test(profile) ? profile : '<profile>'
}

export const ALLOW_CONFIG_COMMAND = `envmgr agent allow ${CONFIG_CAP}`

// The commands the texts name, each for one profile on the machine.
export const configCommands = {
  login: (profile: string) => `envmgr config login --profile ${commandProfile(profile)}`,
  status: (profile: string) => `envmgr config status ${commandProfile(profile)}`,
  accept: (profile: string) => `envmgr config accept ${commandProfile(profile)}`,
  show: (profile: string) => `envmgr profile show ${commandProfile(profile)}`,
}

const UPDATE_MACHINE = 'This machine runs an older envmgr; update envmgr on this machine to attach config-server sources'

// configsrc.ErrorCodes: what the machine's last fetch of the source ended
// with. The Record type makes a missing code a compile error.
const fetchErrors: Record<ConfigErrorCode, string> = {
  no_key: 'no API key was found on the machine for this source',
  key_store_error: 'the machine could not read its OS credential store (it may be locked)',
  unauthorized: 'the config server refused the API key',
  not_found: 'the app or env does not exist on the config server',
  bad_request: 'the config server refused the request (HTTP 4xx)',
  redirect_refused: 'the config server answered with a redirect, which envmgr never follows',
  server_error: 'the config server failed (HTTP 5xx); the machine used its cached copy if it had one',
  unreachable: 'the config server could not be reached (or a plain-http server did not resolve to a loopback address)',
  timeout: 'the config server did not answer in time',
  invalid_response: 'the config server sent an answer too large or not readable',
}

// The hub's fixed texts of the attach and detach routes (section 7):
// ConfigErrorText of the machine's answer codes, then the relay's and the
// hub's own. The panel shows these, never a text it does not know.
export const CONFIG_ERROR_TEXTS = {
  not_granted: 'config-server sources were not allowed on this agent (run `envmgr agent allow config` on it)',
  read_only: 'agent was enrolled read-only; mutations are refused',
  secret_profile: 'profile has secret references; the panel cannot change it (manage it on the machine)',
  source_local: "this profile's config-server source was set on the machine; the parent cannot replace it",
  unknown_operation: 'this machine runs an older envmgr; update envmgr on this machine',
  invalid_request: 'the machine refused the source as invalid; update envmgr on the machine or the parent so both check the same rules',
  config_failed: 'the machine could not change the profile; see the agent log there',
  invalid_answer: 'the machine sent an invalid answer',
  not_found: 'profile not found',
  generic: 'the config-server source change failed on the machine; see the agent log there',
  remote_variable: 'this variable comes from the config server; its value stays on the machine',
  machine_not_found: 'machine not found',
  offline: 'agent is offline',
  busy: 'the machine is busy; try again',
  timeout_applied: 'agent did not answer in time; the change may have been applied',
  timeout: 'agent did not answer in time',
  internal: 'internal error',
} as const

// configErrorText is remote.ConfigErrorText on the panel side: the text of
// a machine's answer code, and the generic text for "" and any other code.
export function configErrorText(code: string): string {
  switch (code) {
    case 'not_granted':
    case 'read_only':
    case 'secret_profile':
    case 'source_local':
    case 'unknown_operation':
    case 'invalid_request':
    case 'config_failed':
    case 'invalid_answer':
    case 'not_found':
      return CONFIG_ERROR_TEXTS[code]
  }
  return CONFIG_ERROR_TEXTS.generic
}

// The attach body's refusal texts, in the hub's check order (section 4.10,
// step 2), and its profile name text.
const body = {
  profileName: 'invalid profile name',
  required: 'server, app and env are required',
  tooLong: 'server must be at most 256 characters',
  notAscii: 'server must use only printable ASCII characters (write an international host name in punycode)',
  notHttps: 'server must be an https URL without user info, query or fragment (plain http only for 127.x.x.x or [::1])',
  grammar:
    "server must be https://<host>[:<port>][/<path>] with a lower-case host of letters, digits, '-' and '.', or http://127.x.x.x[:<port>] or http://[::1][:<port>]; a path may hold only letters, digits, '.', '_', '-' and '/'",
  segment: "app and env must be 1-128 letters, digits, '.', '_' or '-', starting with a letter or digit",
  rules: 'the source breaks the attach rules',
  totpRequired: 'totpCode is required',
}

// HUB_TEXTS are the texts a failure may carry as they are: a code with more
// than one hub text (not_found, timeout) and the 400 texts are recognized by
// their exact words.
const HUB_TEXTS: ReadonlySet<string> = new Set<string>([...Object.values(CONFIG_ERROR_TEXTS), ...Object.values(body)])

// configFailureText is what a failed attach or detach shows. A failed TOTP
// re-check keeps the dialog and the session (401) or says the re-check is
// locked (429); a not_granted or unknown_operation answer for a machine whose
// envmgr is older than MIN_CONFIG_VERSION (or unknown) says to update it;
// every other code shows its fixed text; a text the panel does not know is
// never shown.
export function configFailureText(failure: ConfigFailure, versionSupport: ConfigVersionSupport): string {
  if (failure.message === TOTP_FAILURE_MESSAGE) {
    return failure.status === 429 ? content.totp.lockedOut : content.totp.invalid
  }
  const code = failure.code
  if (code === 'unknown_operation' || (code === 'not_granted' && versionSupport !== 'supported')) {
    return UPDATE_MACHINE
  }
  if (code === 'not_found' || code === 'timeout') {
    return HUB_TEXTS.has(failure.message) ? failure.message : code === 'not_found' ? CONFIG_ERROR_TEXTS.not_found : CONFIG_ERROR_TEXTS.timeout
  }
  if (code === 'offline' || code === 'busy') {
    return CONFIG_ERROR_TEXTS[code]
  }
  if (code === 'relay_error' || failure.status === 500) {
    return CONFIG_ERROR_TEXTS.internal
  }
  if (code !== null) {
    return configErrorText(code)
  }
  if (failure.status === 0) {
    return failure.message
  }
  return HUB_TEXTS.has(failure.message) ? failure.message : contentConfig.failure.other(failure.status)
}

// keyStateText is the API key row of a source.
function keyStateText(profile: string, config: Pick<InventoryConfig, 'keyState' | 'keyScope' | 'setBy'>): string {
  const state: ConfigKeyState | string = config.keyState
  switch (state) {
    case 'stored':
      return config.keyScope === 'server' ? 'API key stored on the machine (server-wide key)' : 'API key stored on the machine'
    case 'env':
      return 'uses $ENVMGR_CONFIG_API_KEY on the machine'
    case 'missing':
      return config.setBy === 'parent'
        ? `no key this source may use: a source set by the parent uses only a key stored for exactly this app/env (never a server-wide key or $ENVMGR_CONFIG_API_KEY); on the machine, after checking that you trust this server, run \`${configCommands.login(profile)}\``
        : `no API key on the machine: run \`${configCommands.login(profile)}\` there`
  }
  return `not checked on the machine yet: run \`${configCommands.status(profile)}\` there`
}

export const contentConfig = {
  commands: configCommands,
  badge: {
    label: 'config-server',
    setByParent: 'set by parent',
    invalid: 'invalid config-server summary',
    // The tooltip and accessible name of a badge.
    describe: (config: Pick<InventoryConfig, 'app' | 'env' | 'server' | 'serverHidden'>) =>
      config.serverHidden || config.server === ''
        ? `config-server source: ${config.app}/${config.env} (server not shown)`
        : `config-server source: ${config.app}/${config.env} on ${config.server}`,
  },
  card: {
    title: 'Config-server source',
    noSource: 'No config-server source',
    invalid: 'the machine sent a config-server summary the parent could not accept',
    rowServer: 'Server',
    rowAppEnv: 'App / Env',
    rowSetBy: 'Set by',
    rowKey: 'API key',
    rowAccept: 'Acceptance',
    rowLastFetch: 'Last fetch',
    rowCached: 'Cached copy',
    rowLastError: 'Last error',
    setByLocal: 'this machine',
    setByParent: 'the parent',
    serverHidden: (profile: string) =>
      `the machine's server URL is too long or not plain ASCII to show here; see \`${configCommands.show(profile)}\` there`,
    keyState: keyStateText,
    needsAccept: (profile: string) =>
      `Not accepted on the machine: it fetches nothing until someone there reviews the profile and runs \`${configCommands.accept(profile)}\`; every change from the parent asks again`,
    accepted: 'Accepted on the machine',
    lastOk: (time: string) => `${time} (as reported by the machine)`,
    never: 'never',
    none: 'none',
    notReported: 'not reported until the machine holds a key for exactly this app/env',
    fetchError: (code: string) =>
      Object.prototype.hasOwnProperty.call(fetchErrors, code) ? fetchErrors[code as ConfigErrorCode] : 'an error the panel does not know',
    lastError: (text: string, time: string | null) => (time ? `${text} (${time})` : text),
    attachButton: 'Attach',
    changeButton: 'Change source',
    detachButton: 'Detach',
    attachLabel: (machine: string) => `Attach a config-server source on ${machine}`,
    changeLabel: (machine: string) => `Change the config-server source on ${machine}`,
    detachLabel: (machine: string) => `Detach the config-server source on ${machine}`,
  },
  banners: {
    offline: 'This machine is offline; its config-server sources can be changed when it is online again.',
    update: UPDATE_MACHINE,
    notAllowed: `Config-server sources are not allowed on this machine. On that machine, run \`${ALLOW_CONFIG_COMMAND}\``,
    readOnly: 'This machine is read-only for this parent; its config-server sources cannot be changed from here.',
    locked: 'This profile has secret references on this machine; the panel cannot change its config-server source.',
    machineUnknown: "The parent could not read this machine's state; reload the page to change its config-server source.",
  },
  variables: {
    local: 'Local overrides',
    remote: 'From the config server',
    remoteValue: 'stays on the machine',
    overridden: 'overridden locally',
    count: (n: number) => (n === 1 ? '1 name' : `${n} names`),
    cut: 'only the first 500 are listed',
    noCache: (profile: string) =>
      `No names from the config server yet: the machine has not fetched this source. It fetches when the profile is activated there, or with \`${configCommands.status(profile)}\`.`,
    parentMissing: 'No names are reported for this source until the machine holds a key for exactly this app/env.',
    tableLabel: (machine: string) => `Variables from the config server on ${machine}`,
    columnName: 'Name',
    columnValue: 'Value',
  },
  attach: {
    titleNew: (machine: string) => `Attach a config-server source on ${machine}`,
    title: (profile: string, machine: string) => `Config-server source of ${profile} on ${machine}`,
    profileLabel: 'Profile',
    profileHelper: 'A profile that does not exist yet is created.',
    serverLabel: 'Server',
    serverPlaceholder: 'https://config.example.com',
    appLabel: 'App',
    envLabel: 'Env',
    totpLabel: 'TOTP code',
    noFetch:
      'Nothing is fetched now. The machine uses this source only after someone there accepts the profile (`envmgr config accept`; asked again after every change from the parent) and only with an API key stored there for exactly this server, app and env (`envmgr config login`); then on every activation of the profile there, including the prompt hook when it is the selected profile.',
    submit: 'Attach',
    cancel: 'Cancel',
    newButton: 'Attach a config-server source',
  },
  detach: {
    title: 'Detach the config-server source',
    message: (profile: string, machine: string) =>
      `Remove the config-server source of ${profile} on ${machine}? Its local overrides stay.`,
    confirm: 'Detach',
    cancel: 'Cancel',
  },
  // What a successful attach or detach says. The page shows the machine's
  // state from its next inventory; these lines come from the hub's answer.
  notices: {
    attached: (profile: string, machine: string, app: string, env: string) =>
      `The config-server source of ${profile} on ${machine} is now ${app}/${env}.`,
    attachUnchanged: (profile: string, machine: string) =>
      `${profile} on ${machine} already had this config-server source; nothing changed.`,
    attachLocal: (profile: string, machine: string) =>
      `${profile} on ${machine} already uses this source, set on the machine itself; it stays the machine's.`,
    keyStored: 'The machine holds a key for exactly this app/env.',
    keyMissing: (profile: string) =>
      `The machine holds no key this source may use: on the machine, after checking that you trust this server, run \`${configCommands.login(profile)}\`.`,
    needsAccept: (profile: string) =>
      `It fetches nothing until someone at the machine runs \`${configCommands.accept(profile)}\`.`,
    detached: (profile: string, machine: string) =>
      `The config-server source of ${profile} on ${machine} was removed; its local overrides stay.`,
    detachUnchanged: (profile: string, machine: string) => `${profile} on ${machine} had no config-server source; nothing changed.`,
    later: 'The page shows the change once the machine sends its next inventory.',
    closeLabel: 'Close the config-server message',
  },
  failure: {
    other: (status: number) => `The config-server source change failed (HTTP ${status}).`,
  },
  columns: {
    columnSource: 'Source',
  },
  audit: {
    detailSource: 'Source',
    // The Details line of a profiles.source-attach entry: target holds the
    // server.
    source: (app: string, env: string, server: string) => (server ? `${app}/${env} on ${server}` : `${app}/${env}`),
  },
  body,
}
