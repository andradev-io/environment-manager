// All page copy and data lives here so components stay presentational. Media names must exist in
// docs/showcase/media (content.test.ts checks it).

/** The release the page announces; update it with each release (see .claude/instructions/cut-a-release.md). */
export const RELEASE = '1.0.0-beta.12'

export const REPO = 'https://github.com/andradev-io/environment-manager'
const RAW = 'https://raw.githubusercontent.com/andradev-io/environment-manager/main/scripts'

export type Lang = 'en' | 'pt'

/** The languages of the page; one choice changes the text, the videos and `<html lang>`. */
export const LANGS: { id: Lang; short: string; label: string; htmlLang: string }[] = [
  { id: 'en', short: 'EN', label: 'English', htmlLang: 'en' },
  { id: 'pt', short: 'PT', label: 'Português', htmlLang: 'pt-BR' },
]

/** The stored choice, else Portuguese for a Portuguese browser, else English. */
export function detectLang(stored: string | null, browser: string): Lang {
  if (stored === 'en' || stored === 'pt') return stored
  return /^pt\b/i.test(browser) ? 'pt' : 'en'
}

export type InstallId = 'unix' | 'windows' | 'source'

export interface InstallTab {
  id: InstallId
  /** Platform names are the same in every language; the source tab takes its label from `UI`. */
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

const FEATURES_EN: Feature[] = [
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

const FEATURES_PT: Feature[] = [
  {
    id: 'profiles',
    title: 'Perfis, por shell',
    body:
      'Um perfil (local, dev, external...) guarda variáveis, entradas de hosts ou ambos. Ao ativar, só aquele shell ' +
      'muda; desativar devolve o que havia antes.',
    bullets: [
      'Várias contas de nuvem, chaves de API, ambientes de um mesmo serviço',
      'bash, zsh, fish, PowerShell e cmd',
      'envmgr run dev -- cmd para rodar uma vez só: nada muda no seu shell',
    ],
    media: 'tui.gif',
    alt: 'A interface de terminal do envmgr navegando e ativando um perfil',
  },
  {
    id: 'config',
    title: 'Variáveis do seu servidor de configuração',
    body:
      'Um perfil pode buscar os valores, somente leitura, em um servidor de configuração. A chave de API fica no ' +
      'cofre de credenciais do sistema, nunca no perfil, e a última resposta boa fica em cache para uso offline.',
    bullets: ['Somente HTTPS (exceto localhost), com tempo limite curto', 'Valores locais de envmgr set têm prioridade sobre os remotos'],
    media: 'config-server.gif',
    alt: 'Um perfil buscado no servidor de configuração e depois servido do cache com o servidor fora do ar',
  },
  {
    id: 'hosts',
    title: 'Um arquivo hosts confiável',
    body:
      'O envmgr só edita as linhas entre BEGIN envmgr e END envmgr. Todo o resto fica byte a byte, e um backup é ' +
      'gravado antes de cada alteração. --dry-run mostra o diff primeiro.',
    bullets: ['Perfis podem ter entradas de hosts, aplicadas só quando você pede', 'Ele nunca se eleva sozinho'],
    media: 'hosts.gif',
    alt: 'Um diff em dry-run e depois a escrita real do bloco gerenciado no hosts',
  },
  {
    id: 'dotfiles',
    title: 'Dotfiles, ligados por um manifesto',
    body:
      'Seu repositório de dotfiles continua sendo a fonte da verdade. Descreva em .dotfiles.config.json para onde vai ' +
      'cada arquivo; o envmgr cria o link e move o que estava no caminho para um backup com data.',
    bullets: ['unlink restaura os backups', 'No Windows, --copy quando links simbólicos não são permitidos'],
    media: 'dotfiles.gif',
    alt: 'Clonando um repositório de dotfiles e ligando os arquivos, com backup do arquivo substituído',
  },
]

export const FEATURES: Record<Lang, Feature[]> = { en: FEATURES_EN, pt: FEATURES_PT }

export interface Extra {
  title: string
  body: string
}

const EXTRAS_EN: Extra[] = [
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
    title: 'AI agents (MCP)',
    body:
      'envmgr mcp lets Claude Code or another MCP client read profile names, previews and status over stdio. ' +
      'Read-only, and it never returns values or secrets.',
  },
  {
    title: 'Self-updating',
    body:
      'envmgr update fetches the newest release, verifies its SHA-256 and swaps the binary. Linux, macOS and ' +
      'Windows on amd64 and arm64.',
  },
  {
    title: 'Config servers by name',
    body:
      'envmgr config server add home saves a server, config server use switches between them like kubectl contexts, and ' +
      'config get reads one value or a whole configuration without creating a profile.',
  },
  {
    title: 'In your prompt and shell',
    body:
      'envmgr prompt shows the active profile and config server. Next release: plugins for starship, oh-my-zsh, fish, ' +
      'oh-my-posh, Powerlevel10k and tmux, plus Tab completion of names.',
  },
]

const EXTRAS_PT: Extra[] = [
  {
    title: 'Outra máquina',
    body:
      'Um servidor emite um código de entrada de uso único, que expira. O cliente se conecta por TLS fixado e só ' +
      'aceita ordens dele; somente leitura, se você pedir. Nenhuma execução remota de comandos, nunca.',
  },
  {
    title: 'Bandeja e hook do prompt',
    body:
      'envmgr select dev (ou o ícone na bandeja do Windows) escolhe o perfil da máquina toda; shells abertos com o ' +
      'hook seguem a escolha no próximo prompt e recebem as edições do perfil ativo.',
  },
  {
    title: 'Agentes de IA (MCP)',
    body:
      'envmgr mcp deixa o Claude Code ou outro cliente MCP ler nomes de perfis, prévias e status via stdio. ' +
      'Somente leitura, e nunca devolve valores nem segredos.',
  },
  {
    title: 'Atualização própria',
    body:
      'envmgr update baixa a versão mais nova, confere o SHA-256 e troca o binário. Linux, macOS e Windows em ' +
      'amd64 e arm64.',
  },
  {
    title: 'Servidores de configuração por nome',
    body:
      'envmgr config server add home salva um servidor, config server use alterna entre eles como contextos do kubectl, ' +
      'e config get lê um valor ou a configuração inteira sem criar um perfil.',
  },
  {
    title: 'No seu prompt e shell',
    body:
      'envmgr prompt mostra o perfil ativo e o servidor de configuração. Na próxima versão: plugins para starship, ' +
      'oh-my-zsh, fish, oh-my-posh, Powerlevel10k e tmux, e nomes completados com Tab.',
  },
]

export const EXTRAS: Record<Lang, Extra[]> = { en: EXTRAS_EN, pt: EXTRAS_PT }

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
export const DEMOS: Record<'main' | 'configServer', Record<Lang, Recording>> = {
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

const UI_EN = {
  pageTitle: 'envmgr: environment profiles for your shell',
  language: 'Language',
  sections: 'Sections',
  nav: { install: 'Install', demo: 'Demo', features: 'Features', how: 'How it works' },
  onGitHub: 'envmgr on GitHub',
  toLight: 'Switch to light mode',
  toDark: 'Switch to dark mode',
  footer: { source: 'Source', releases: 'Releases', docs: 'Docs', issue: 'Report an issue', license: 'License' },
  headline: 'One terminal tool for your',
  headlineAccent: 'environment',
  lead:
    'Named profiles of environment variables per shell session, a managed hosts-file block, your dotfiles, and other ' +
    'machines you control. No daemon, no shell plugin required.',
  installButton: 'Install envmgr',
  github: 'View on GitHub',
  heroAlt: 'Terminal recording: envmgr use dev sets a variable, envmgr deactivate restores it',
  installTitle: 'Install',
  installBody:
    'The script downloads the archive for your OS and architecture from the latest release and checks its SHA-256 ' +
    'against checksums.txt before installing.',
  platform: 'Platform',
  fromSource: 'From source',
  installed: 'Already installed? envmgr update upgrades in place.',
  copy: 'Copy',
  copied: 'Copied',
  copyLabel: 'Copy to clipboard',
  demoTitle: 'See it run',
  demoBody: 'A server and a laptop, recorded from the compose lab in the repository. Narrated, and every step is captioned.',
  demoMain: 'envmgr walkthrough: a machine joins a server and gets its configuration',
  configTitle: 'Config server',
  optional: 'Optional',
  configBody: 'envmgr works without one. If you already run a config server, a profile can read its variables from it.',
  demoConfig: 'Optional: a profile that reads its variables from a config server',
  steps: 'Steps in the video',
  muted: 'Muted · turn on sound',
  featuresTitle: 'What it does',
  featuresBody: 'Every clip is recorded from the real binary, in a throwaway sandbox.',
  howTitle: 'Why it prints shell code',
  howBody:
    "A program cannot change its parent shell's environment. So use and deactivate print code for the shell to " +
    'evaluate, the way direnv does. Messages go to stderr; if anything fails, stdout stays empty and nothing is ' +
    'evaluated.',
}

export type Strings = typeof UI_EN

const UI_PT: Strings = {
  pageTitle: 'envmgr: perfis de ambiente para o seu shell',
  language: 'Idioma',
  sections: 'Seções',
  nav: { install: 'Instalar', demo: 'Demo', features: 'Recursos', how: 'Como funciona' },
  onGitHub: 'envmgr no GitHub',
  toLight: 'Mudar para o modo claro',
  toDark: 'Mudar para o modo escuro',
  footer: { source: 'Código', releases: 'Versões', docs: 'Documentação', issue: 'Relatar um problema', license: 'Licença' },
  headline: 'Uma só ferramenta de terminal para o seu',
  headlineAccent: 'ambiente',
  lead:
    'Perfis nomeados de variáveis de ambiente por sessão de shell, um bloco gerenciado no arquivo hosts, seus ' +
    'dotfiles e outras máquinas que você controla. Sem daemon e sem plugin de shell.',
  installButton: 'Instalar o envmgr',
  github: 'Ver no GitHub',
  heroAlt: 'Gravação de terminal: envmgr use dev define uma variável e envmgr deactivate a restaura',
  installTitle: 'Instalar',
  installBody:
    'O script baixa o pacote do seu sistema e arquitetura da versão mais recente e confere o SHA-256 com o ' +
    'checksums.txt antes de instalar.',
  platform: 'Plataforma',
  fromSource: 'Do código-fonte',
  installed: 'Já tem instalado? envmgr update atualiza no lugar.',
  copy: 'Copiar',
  copied: 'Copiado',
  copyLabel: 'Copiar para a área de transferência',
  demoTitle: 'Veja funcionando',
  demoBody: 'Um servidor e um notebook, gravados no laboratório compose do repositório. Com narração e legenda em cada passo.',
  demoMain: 'Demonstração do envmgr: uma máquina entra em um servidor e recebe sua configuração',
  configTitle: 'Servidor de configuração',
  optional: 'Opcional',
  configBody: 'O envmgr funciona sem ele. Se você já tem um servidor de configuração, um perfil pode ler as variáveis dele.',
  demoConfig: 'Opcional: um perfil que lê as variáveis de um servidor de configuração',
  steps: 'Passos do vídeo',
  muted: 'Sem som · ativar áudio',
  featuresTitle: 'O que ele faz',
  featuresBody: 'Cada clipe foi gravado com o binário real, em um ambiente descartável.',
  howTitle: 'Por que ele imprime código de shell',
  howBody:
    'Um programa não consegue mudar o ambiente do shell que o chamou. Por isso use e deactivate imprimem código para ' +
    'o shell avaliar, como o direnv faz. As mensagens vão para o stderr; se algo falhar, o stdout fica vazio e nada ' +
    'é avaliado.',
}

export const UI: Record<Lang, Strings> = { en: UI_EN, pt: UI_PT }
