// All page copy and data lives here so components stay presentational. Media names must exist in
// docs/showcase/media (content.test.ts checks it).

/** The release the page announces; update it with each release (see .claude/instructions/cut-a-release.md). */
export const RELEASE = '1.0.0-beta.9'

export const REPO = 'https://github.com/andradev-io/environment-manager'
const RAW = 'https://raw.githubusercontent.com/andradev-io/environment-manager/main/scripts'

export type InstallId = 'unix' | 'windows' | 'source'

export interface InstallTab {
  id: InstallId
  label: string
  command: string
}

export const INSTALL_TABS: InstallTab[] = [
  { id: 'unix', label: 'Linux / macOS', command: `curl -fsSL ${RAW}/install.sh | sh` },
  { id: 'windows', label: 'Windows', command: `irm ${RAW}/install.ps1 | iex` },
  {
    id: 'source',
    label: 'From source',
    command: 'go install github.com/andradev-io/environment-manager@latest',
  },
]

/** Pick the install tab that fits the visitor's OS; Linux/macOS when unknown. */
export function detectInstall(userAgent: string): InstallId {
  return /windows/i.test(userAgent) ? 'windows' : 'unix'
}

export interface Feature {
  id: string
  title: string
  body: string
  bullets: string[]
  media: string
  alt: string
}

export const FEATURES: Feature[] = [
  {
    id: 'profiles',
    title: 'Profiles, per shell',
    body:
      'A profile (local, dev, external...) holds variables, hosts entries, or both. Activate one and only that shell ' +
      'changes; deactivate puts back what was there.',
    bullets: [
      'Several cloud accounts, API keys, environments of one service',
      'bash, zsh, fish, PowerShell and cmd',
      'envmgr run dev -- cmd for a one-off: nothing changes in your shell',
    ],
    media: 'tui.gif',
    alt: 'The envmgr terminal UI browsing and activating a profile',
  },
  {
    id: 'config',
    title: 'Variables from your config server',
    body:
      'A profile can pull its values, read-only, from a config server. The API key lives in the OS credential store, ' +
      'never in the profile, and the last good answer is cached for offline use.',
    bullets: ['HTTPS only (localhost excepted), short timeout', 'Local envmgr set values override remote ones'],
    media: 'config-server.gif',
    alt: 'A profile fetched from the config server, then served from the cache while the server is down',
  },
  {
    id: 'hosts',
    title: 'A hosts file you can trust',
    body:
      'envmgr only edits the lines between BEGIN envmgr and END envmgr. Everything else stays byte for byte, and a ' +
      'backup is written before every change. --dry-run shows the diff first.',
    bullets: ['Profiles can carry hosts entries, applied only when you ask', 'It never elevates itself'],
    media: 'hosts.gif',
    alt: 'A dry-run diff, then the real write of the managed hosts block',
  },
  {
    id: 'dotfiles',
    title: 'Dotfiles, linked from a manifest',
    body:
      'Your dotfiles repo stays the source of truth. Describe where each file goes in .dotfiles.config.json; envmgr ' +
      'links it and moves whatever was in the way to a dated backup.',
    bullets: ['unlink restores the backups', 'On Windows, --copy when symlinks are not allowed'],
    media: 'dotfiles.gif',
    alt: 'Cloning a dotfiles repo and linking its files, with a backup of the replaced file',
  },
]

export interface Extra {
  title: string
  body: string
}

export const EXTRAS: Extra[] = [
  {
    title: 'Another machine',
    body:
      'A parent issues a single-use, expiring join code. The child dials out over pinned TLS and takes orders only ' +
      'from that parent; read-only on request. No remote command execution, ever.',
  },
  {
    title: 'Tray and prompt hook',
    body:
      'envmgr select dev (or the Windows tray icon) picks a machine-wide profile; open shells with the hook follow ' +
      'it on their next prompt, and pick up edits to the profile they have active.',
  },
  {
    title: 'Self-updating',
    body:
      'envmgr update fetches the newest release, verifies its SHA-256 and swaps the binary. Linux, macOS and ' +
      'Windows on amd64 and arm64.',
  },
]

export type DemoLang = 'en' | 'pt'

export const DEMO_LANGS: { id: DemoLang; label: string; htmlLang: string }[] = [
  { id: 'en', label: 'English', htmlLang: 'en' },
  { id: 'pt', label: 'Português', htmlLang: 'pt-BR' },
]

export interface Chapter {
  /** Seconds from the start of the video. */
  at: number
  label: string
}

export interface Recording {
  video: string
  poster: string
  chapters: Chapter[]
}

/**
 * The recorded walkthroughs, one file set per language (lab/demo/record.sh writes them). Each has its own chapter
 * times: copy what the recording prints.
 */
export const DEMOS: Record<'main' | 'configServer', Record<DemoLang, Recording>> = {
  main: {
    en: {
      video: 'demo.mp4',
      poster: 'demo-poster.jpg',
      chapters: [
        { at: 0, label: 'Introduction' },
        { at: 6, label: 'Create the admin account' },
        { at: 23.3, label: 'Start the machines' },
        { at: 47, label: 'Invite a machine' },
        { at: 59, label: 'The laptop joins' },
        { at: 83.7, label: 'See it in the panel' },
        { at: 93.4, label: 'Use a profile in a shell' },
        { at: 112.4, label: 'Keep a secret in gopass' },
        { at: 134.4, label: 'Set a variable from the panel' },
        { at: 145, label: 'It is on the laptop' },
      ],
    },
    pt: {
      video: 'demo.pt.mp4',
      poster: 'demo-poster.pt.jpg',
      chapters: [
        { at: 0, label: 'Introdução' },
        { at: 6, label: 'Criar a conta de administrador' },
        { at: 24, label: 'Subir as máquinas' },
        { at: 47.7, label: 'Convidar uma máquina' },
        { at: 60.6, label: 'O notebook entra' },
        { at: 85.1, label: 'Ver no painel' },
        { at: 95, label: 'Usar um perfil no shell' },
        { at: 113.7, label: 'Guardar um segredo no gopass' },
        { at: 136.3, label: 'Definir uma variável pelo painel' },
        { at: 146.9, label: 'Ela está no notebook' },
      ],
    },
  },
  configServer: {
    en: {
      video: 'demo-config-server.mp4',
      poster: 'demo-config-server-poster.jpg',
      chapters: [
        { at: 0, label: 'Introduction' },
        { at: 6, label: 'Team settings in a config server' },
        { at: 18.8, label: 'Add a setting' },
        { at: 28.8, label: 'Use it in a shell' },
      ],
    },
    pt: {
      video: 'demo-config-server.pt.mp4',
      poster: 'demo-config-server-poster.pt.jpg',
      chapters: [
        { at: 0, label: 'Introdução' },
        { at: 6, label: 'Configurações do time em um servidor' },
        { at: 20.4, label: 'Adicionar um item' },
        { at: 30.5, label: 'Usar no shell' },
      ],
    },
  },
}

export const HOW_SNIPPET = `# bash, zsh
eval "$(envmgr use dev)"
eval "$(envmgr deactivate)"

# PowerShell
envmgr use dev --shell powershell | Invoke-Expression`
