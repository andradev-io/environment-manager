// Test fixtures of the Dotfiles tab, shaped exactly like the hub's JSON
// (design note section 5; internal/remote/dotfiles_proto.go): entry fields
// are omitempty (an empty one is left out), DotfilesRepo fields are always
// present, a Go nil slice arrives as null, errors are {"error", "code"} and a
// 409 plan_changed carries the new plan under "plan". Used by tests only.

export const PLAN_A = '3f2a9c1d0e4b5a697887766554433221ffeeddccbbaa99887766554433221100'
export const PLAN_B = '9b1c0d2e3f4a5b6c7d8e9f00112233445566778899aabbccddeeff0011223344'
export const PLAN_COPY = 'c0ffee00c0ffee00c0ffee00c0ffee00c0ffee00c0ffee00c0ffee00c0ffee00'

export const repoClean = {
  git: true,
  branch: 'main',
  head: '3f2a9c1d0e4b',
  upstream: 'origin/main',
  ahead: 0,
  behind: 2,
  dirty: 0,
}

export const repoDirty = { ...repoClean, dirty: 3 }

// A registered folder that is not a git work tree: repoBlock still sends
// every field, each one empty or zero.
export const repoNotGit = {
  git: false,
  branch: '',
  head: '',
  upstream: '',
  ahead: 0,
  behind: 0,
  dirty: 0,
}

// A Linux machine that allows dotfiles control, with the inventory's git
// detail (only sent while the allowance is in effect).
export const grantedMachine = {
  name: 'devbox',
  role: 'rw',
  caps: ['inventory', 'dotfiles'],
  enrolledAt: '2026-12-01T10:00:00Z',
  lastSeen: '2026-12-09T09:00:00Z',
  online: true,
  inventory: {
    system: {
      os: 'linux',
      arch: 'amd64',
      distroId: 'debian',
      distroVersion: '12',
      hostname: 'devbox',
      envmgrVersion: '1.0.0-beta.12',
      shells: null,
    },
    profiles: null,
    dotfiles: {
      registered: true,
      linksOk: 7,
      linksBroken: 1,
      detail: { branch: 'main', head: '3f2a9c1d0e4b', upstream: 'origin/main', ahead: 1, behind: 2, dirty: 0, notInPlace: 2 },
    },
    hash: 'a1b2c3',
    collectedAt: '2026-12-09T08:59:00Z',
  },
}

export const statusAnswer = {
  machine: 'devbox',
  registered: true,
  repo: repoClean,
  entries: [
    { src: 'bash/.bashrc', dest: '~/.bashrc', target: '~/.bashrc', state: 'ok' },
    { src: 'git/.gitconfig', dest: '$HOME/.gitconfig', target: '~/.gitconfig', state: 'conflict' },
    { src: 'etc/motd', dest: '/etc/motd', name: 'motd', state: 'refused' },
  ],
  counts: { total: 3, inPlace: 1, notInPlace: 2 },
}

export function planAnswer(planId = PLAN_A, mode: 'link' | 'copy' = 'link') {
  return {
    machine: 'devbox',
    mode,
    planId,
    repo: repoClean,
    entries: [
      { src: 'bash/.bashrc', dest: '~/.bashrc', target: '~/.bashrc', state: 'ok', op: 'ok' },
      {
        src: 'git/.gitconfig',
        dest: '$HOME/.gitconfig',
        target: '~/.gitconfig',
        state: 'conflict',
        op: mode === 'copy' ? 'would-copied' : 'would-linked',
        backup: '.gitconfig.envmgr-bak-20261209-101500',
      },
      { src: 'ssh/config', dest: '~/.ssh/config', target: '~/.ssh/config', state: 'missing', op: mode === 'copy' ? 'would-copied' : 'would-linked' },
      { src: 'etc/motd', dest: '/etc/motd', name: 'motd', state: 'refused', op: 'failed', reason: 'refused', failed: true },
    ],
    counts: { change: 2, ok: 1, skipped: 0, refused: 1 },
  }
}

// The new plan a plan_changed answer carries: ~/.ssh/config appeared in the
// meantime, so it is now in the way and would be moved aside. The machine
// made this plan at link time, 30 s after the first: every backup name holds
// that time (internal/dotfiles backupName), so ~/.gitconfig's backup is named
// anew although nothing about it changed.
export const changedPlan = {
  machine: 'devbox',
  mode: 'link',
  planId: PLAN_B,
  repo: repoClean,
  entries: [
    { src: 'bash/.bashrc', dest: '~/.bashrc', target: '~/.bashrc', state: 'ok', op: 'ok' },
    {
      src: 'git/.gitconfig',
      dest: '$HOME/.gitconfig',
      target: '~/.gitconfig',
      state: 'conflict',
      op: 'would-linked',
      backup: '.gitconfig.envmgr-bak-20261209-101530',
    },
    {
      src: 'ssh/config',
      dest: '~/.ssh/config',
      target: '~/.ssh/config',
      state: 'conflict',
      op: 'would-linked',
      backup: 'config.envmgr-bak-20261209-101530',
    },
    { src: 'etc/motd', dest: '/etc/motd', name: 'motd', state: 'refused', op: 'failed', reason: 'refused', failed: true },
  ],
  counts: { change: 2, ok: 1, skipped: 0, refused: 1 },
}

// The new plan a plan_changed answer carries when only something the rows do
// not show changed: the ~/.gitconfig in the way was modified (its size and
// mtime are in the plan id), so the id moved, and the plan, made 30 s later,
// names the same backup with its own time.
export const touchedPlan = {
  machine: 'devbox',
  mode: 'link',
  planId: PLAN_B,
  repo: repoClean,
  entries: [
    { src: 'bash/.bashrc', dest: '~/.bashrc', target: '~/.bashrc', state: 'ok', op: 'ok' },
    {
      src: 'git/.gitconfig',
      dest: '$HOME/.gitconfig',
      target: '~/.gitconfig',
      state: 'conflict',
      op: 'would-linked',
      backup: '.gitconfig.envmgr-bak-20261209-101530',
    },
    { src: 'ssh/config', dest: '~/.ssh/config', target: '~/.ssh/config', state: 'missing', op: 'would-linked' },
    { src: 'etc/motd', dest: '/etc/motd', name: 'motd', state: 'refused', op: 'failed', reason: 'refused', failed: true },
  ],
  counts: { change: 2, ok: 1, skipped: 0, refused: 1 },
}

// The new plan a plan_changed answer carries when the person at the machine
// linked in the meantime: everything that can be linked is in place, so the
// new plan has nothing to change.
export const linkedMeanwhilePlan = {
  machine: 'devbox',
  mode: 'link',
  planId: PLAN_B,
  repo: repoClean,
  entries: [
    { src: 'bash/.bashrc', dest: '~/.bashrc', target: '~/.bashrc', state: 'ok', op: 'ok' },
    { src: 'git/.gitconfig', dest: '$HOME/.gitconfig', target: '~/.gitconfig', state: 'ok', op: 'ok' },
    { src: 'ssh/config', dest: '~/.ssh/config', target: '~/.ssh/config', state: 'ok', op: 'ok' },
    { src: 'etc/motd', dest: '/etc/motd', name: 'motd', state: 'refused', op: 'failed', reason: 'refused', failed: true },
  ],
  counts: { change: 0, ok: 3, skipped: 0, refused: 1 },
}

export const inPlacePlan = {
  machine: 'devbox',
  mode: 'link',
  planId: PLAN_A,
  repo: repoClean,
  entries: [{ src: 'bash/.bashrc', dest: '~/.bashrc', target: '~/.bashrc', state: 'ok', op: 'ok' }],
  counts: { change: 0, ok: 1, skipped: 0, refused: 0 },
}

export const linkAnswer = {
  machine: 'devbox',
  mode: 'link',
  planId: PLAN_A,
  entries: [
    { src: 'bash/.bashrc', dest: '~/.bashrc', target: '~/.bashrc', op: 'ok' },
    { src: 'git/.gitconfig', dest: '$HOME/.gitconfig', target: '~/.gitconfig', op: 'linked', backup: '.gitconfig.envmgr-bak-20261209-101500' },
    { src: 'ssh/config', dest: '~/.ssh/config', target: '~/.ssh/config', op: 'failed', reason: 'changed_since_checked', failed: true },
    { src: 'etc/motd', dest: '/etc/motd', name: 'motd', op: 'failed', reason: 'refused', failed: true },
  ],
  counts: { changed: 1, ok: 1, skipped: 0, failed: 2 },
}

export const pullAnswer = {
  machine: 'devbox',
  repo: { ...repoClean, head: '9b1c0d2e3f4a', behind: 0 },
  pulled: { from: '3f2a9c1d0e4b', to: '9b1c0d2e3f4a' },
  changed: true,
}

export const pullUpToDate = {
  machine: 'devbox',
  repo: repoClean,
  pulled: { from: '3f2a9c1d0e4b', to: '3f2a9c1d0e4b' },
  changed: false,
}

export const unlinkPreview = {
  machine: 'devbox',
  dryRun: true,
  recorded: 3,
  entries: [
    { src: 'bash/.bashrc', target: '~/.bashrc', op: 'unlinked' },
    { src: 'git/.gitconfig', target: '~/.gitconfig', op: 'unlinked+would-restore', backup: '.gitconfig.envmgr-bak-20261209-101500', newerBackups: 1 },
    { src: 'vim/.vimrc', target: '~/.vimrc', op: 'kept', reason: 'copy_kept' },
  ],
  counts: { unlinked: 2, restored: 0, kept: 1, gone: 0, failed: 0 },
}

export const unlinkAnswer = {
  machine: 'devbox',
  dryRun: false,
  recorded: 3,
  entries: [
    { src: 'bash/.bashrc', target: '~/.bashrc', op: 'unlinked' },
    { src: 'git/.gitconfig', target: '~/.gitconfig', op: 'unlinked+restored', backup: '.gitconfig.envmgr-bak-20261209-101500', newerBackups: 1 },
    { src: 'vim/.vimrc', target: '~/.vimrc', op: 'kept', reason: 'copy_kept' },
  ],
  counts: { unlinked: 2, restored: 1, kept: 1, gone: 0, failed: 0 },
}

// A broken dry-run answer without the dryRun flag (the hub always sends it):
// the panel must not read it as a dry run.
export const unlinkPreviewWithoutFlag = {
  machine: 'devbox',
  recorded: 3,
  entries: unlinkPreview.entries,
  counts: unlinkPreview.counts,
}

export const unlinkNothing = {
  machine: 'devbox',
  dryRun: true,
  recorded: 0,
  entries: null,
  counts: { unlinked: 0, restored: 0, kept: 0, gone: 0, failed: 0 },
}

export function errorAnswer(error: string, code: string) {
  return { error, code }
}

export function planChangedAnswer(plan: unknown = changedPlan) {
  return { error: 'the plan changed; review the new plan', code: 'plan_changed', plan }
}
