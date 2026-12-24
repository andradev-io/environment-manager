// inviteFlags are the `envmgr parent invite` flags that give a machine role
// and caps: an invite grants inventory unless --no-inventory, and hosts only
// with --allow-hosts.
function inviteFlags(role: string, caps: readonly string[]): string[] {
  return [
    ...(role === 'ro' ? ['--read-only'] : []),
    ...(caps.includes('hosts') ? ['--allow-hosts'] : []),
    ...(caps.includes('inventory') ? [] : ['--no-inventory']),
  ]
}

// grantBackSteps says how a machine gets role and caps: the panel can only
// remove grants, so the machine is revoked on the parent, invited again
// under its own name (an invite without --name makes a second machine, and
// one with the name is refused until the revoke), and joins again with the
// new code, replacing its parent binding (--force). A revoke drops the
// machine's tags and stored inventory. No invite gives dotfiles or
// packages: a new binding starts without the machine's own allowances, so a
// machine that holds one is told to allow it again after the join.
function grantBackSteps(machine: string, role: string, caps: readonly string[]): string {
  const invite = ['envmgr parent invite --name', machine, ...inviteFlags(role, caps)].join(' ')
  const dotfiles = caps.includes('dotfiles')
    ? ' The new join starts without dotfiles control: run `envmgr agent allow dotfiles` on the machine after it to allow it again.'
    : ''
  const packages = caps.includes('packages')
    ? ' The new join starts without package requests: run `envmgr agent allow packages` on the machine after it to allow them again.'
    : ''
  const config = caps.includes('config')
    ? ' The new join starts without config-server sources from the parent: run `envmgr agent allow config` on the machine after it to allow them again.'
    : ''
  return `on the parent run \`envmgr parent revoke ${machine}\`, then \`${invite}\`; on the machine run \`envmgr join <code> --force\` with the code the invite prints. The revoke also drops the machine's tags.${dotfiles}${packages}${config}`
}

// LOCAL_ALLOWANCES end the warning for removing a grant the person at the
// machine gives (`envmgr agent allow dotfiles|packages|config`), never an invite:
// removing it drops the hub's copy at once, the machine deletes its
// allowance when it next checks in, and only that person gives it back.
const LOCAL_ALLOWANCES: Readonly<Record<string, string>> = {
  dotfiles: 'dotfiles control is allowed on the machine itself, which deletes its allowance when it next checks in; to get it back, run `envmgr agent allow dotfiles` on the machine.',
  packages: 'package requests are allowed on the machine itself, which deletes its allowance when it next checks in; to get it back, run `envmgr agent allow packages` on the machine.',
  config: 'config-server sources are allowed on the machine itself, which deletes its allowance when it next checks in; to get it back, run `envmgr agent allow config` on the machine.',
}

export const content = {
  login: {
    passwordLabel: 'Password',
    totpLabel: 'TOTP Code',
    submitButton: 'Sign in',
    errorGeneric: 'Invalid credentials',
    errorLocked: 'Too many attempts. Please wait before trying again.',
  },
  machines: {
    title: 'MACHINES',
    onlineCount: (count: number) => `${count} online`,
    empty: 'No machines enrolled. Invite one with `envmgr parent invite`.',
    statusOnline: 'Online',
    statusOffline: 'Offline',
    lastSeen: (time: string) => `Last seen: ${time}`,
    lastSeenNever: 'Last seen: never',
    tagsLoadError: (message: string) => `Tags could not be loaded (${message}). Editing tags stays off until they load.`,
  },
  machineDetail: {
    tabSystem: 'System',
    tabProfiles: 'Profiles',
    tabHosts: 'Hosts',
    tabDotfiles: 'Dotfiles',
    tabPackages: 'Packages',
    tabGrants: 'Grants',
    noInventory: 'No inventory collected yet. Wait for the next sync or check child connectivity.',
    notConfigured: 'Not configured',
    noProfiles: 'No profiles on this machine',
    noRemovableGrants: 'No removable grants on this machine',
    appliedProfile: (name: string) => `Applied: ${name}`,
    // A later read of the machine failed: the page keeps the last one.
    reloadFailed: (message: string) =>
      `The machine could not be read again (${message}). This page shows it as last read.`,
    // The managed hosts block. Its entries are reported only by a machine
    // that granted hosts editing (and runs an envmgr that sends them).
    hostsNoEntries: (count: number) =>
      `${count} ${count === 1 ? 'group' : 'groups'}; this machine does not report the entries`,
    hostsEmptyBlock: '(empty)',
    hostsGroupLabel: (name: string) => `Hosts group ${name}`,
    hostsGroupEnabled: 'Enabled',
    hostsGroupDisabled: 'Disabled',
    hostsGroupNoEntries: 'No entries in this group',
    hostsIpColumn: 'IP address',
    hostsHostnamesColumn: 'Hostnames',
    hostsTruncated: 'The list is cut short: the machine sends at most 64 groups, 256 entries per group, 1024 entries in all and 16 hostnames per entry.',
  },
  profiles: {
    title: 'PROFILES',
    searchPlaceholder: 'Filter by name...',
    columnName: 'Name',
    columnMachines: 'Machines',
    columnVars: 'Variables',
    columnLocked: 'Locked',
    empty: 'No profiles found across enrolled machines.',
  },
  profileDetail: {
    lockedBanner: 'This profile contains secret references. Values cannot be viewed from the panel.',
    revealButton: 'Reveal',
    hideButton: 'Hide',
    // Accessible names of the per-variable buttons: the visible text plus
    // the variable and machine, so each control is told apart.
    revealLabel: (variable: string, machine: string) => `Reveal ${variable} on ${machine}`,
    hideLabel: (variable: string, machine: string) => `Hide ${variable} on ${machine}`,
    maskedValue: '••••••••',
    emptyValue: '(empty)',
    noVariables: 'No variables',
    // Shown when the profile was deleted on its last machine.
    noInstances: (profile: string) => `Profile ${profile} is on no machine now.`,
    hostsEntries: (count: number) => `${count} hosts entries`,
    remoteWritten: 'Remote written',
  },
  reveal: {
    title: (name: string) => `Reveal ${name}`,
    totpLabel: 'TOTP Code',
    confirmButton: 'Reveal',
    cancelButton: 'Cancel',
    copyButton: 'Copy',
  },
  // A failed TOTP re-check: the hub says only "invalid TOTP code" (it never
  // tells a wrong code from a replayed one), as a 401 or, once locked out
  // for a while, as a 429. The hub ends the session on its fifth wrong code
  // in a row and answers 429 (the next request then goes to the sign-in
  // page); a lock on the client address answers 429 for up to a minute and
  // keeps the session.
  totp: {
    invalid: 'Wrong or already used code (invalid TOTP code). Each code works once: wait for the next one and try again.',
    lockedOut: 'Too many wrong codes (invalid TOTP code). Five wrong codes in a row end your session: sign in again when the panel asks. If it does not, wait up to a minute, then try again with a new code.',
  },
  writes: {
    setButton: 'Set variable',
    // Accessible names of a machine's Set variable and Delete profile
    // buttons: the visible text plus the machine, so each machine's buttons
    // are told apart.
    setLabel: (machine: string) => `Set variable on ${machine}`,
    setDialogTitle: (machine: string) => `Set variable on ${machine}`,
    // The page's notices after a successful set (once the dialog has
    // closed), unset and delete. They name what was written, never a value.
    setApplied: (variable: string, machine: string) => `${variable} set on ${machine}.`,
    unsetApplied: (variable: string, machine: string) => `${variable} unset on ${machine}.`,
    deleteApplied: (profile: string, machine: string) => `Profile ${profile} deleted on ${machine}.`,
    // Accessible names (and tooltips) of the close buttons of the page's
    // write error and write notice, which can show together.
    errorCloseLabel: 'Close write error',
    noticeCloseLabel: 'Close write notice',
    variableLabel: 'Variable',
    valueLabel: 'Value',
    unsetButton: 'Unset',
    unsetLabel: (variable: string, machine: string) => `Unset ${variable} on ${machine}`,
    deleteButton: 'Delete profile',
    deleteLabel: (machine: string) => `Delete profile on ${machine}`,
    confirmDelete: (machine: string) => `Delete this profile on ${machine}? The profile is removed from that machine.`,
    confirmButton: 'Apply',
    cancelButton: 'Cancel',
  },
  hosts: {
    // The steps keep the machine's role and other grants (role and caps as
    // the hub lists them) and add hosts.
    notGranted: (machine: string, role: string, caps: readonly string[]) =>
      `Hosts editing is not granted for this machine. To grant it, ${grantBackSteps(machine, role, [...caps, 'hosts'])}` +
      (role === 'ro' ? ' A read-only machine refuses hosts edits even then: leave out --read-only to allow them.' : ''),
    applyProfileLabel: 'Apply profile hosts',
    unapplyButton: 'Unapply',
    addEntryButton: 'Add entry',
    removeEntryButton: 'Remove entry',
    ipLabel: 'IP address',
    hostnamesLabel: 'Hostnames (space separated)',
    groupLabel: 'Group',
    hostnameLabel: 'Hostname',
    enableButton: 'Enable group',
    disableButton: 'Disable group',
    dryRunButton: 'Dry run',
    // Accessible names of the Hosts tab's repeated controls (two Dry run
    // buttons, three Group fields): the visible text plus the form each
    // belongs to, so the forms' controls are told apart.
    dryRunApplyLabel: 'Dry run apply',
    dryRunUnapplyLabel: 'Dry run unapply',
    addGroupLabel: 'Group (add entry)',
    removeGroupLabel: 'Group (remove entry)',
    toggleGroupLabel: 'Group (enable or disable)',
    diffTitle: 'Result',
    applyDialogTitle: (machine: string, profile: string) => `Apply ${profile} hosts on ${machine}`,
    unapplyDialogTitle: (machine: string) => `Unapply hosts on ${machine}`,
  },
  grants: {
    removeButton: 'Remove grant',
    // Accessible name of a grant row's Remove grant button: the visible text
    // plus the grant, so each row's button is told apart.
    removeLabel: (cap: string) => `Remove grant ${cap}`,
    removeDialogTitle: (machine: string, cap: string) => `Remove ${cap} grant from ${machine}`,
    // cap is the grant being removed; role and caps are the machine's now,
    // that grant included: the steps give them all back. dotfiles,
    // packages and config are not invite grants but the machine's own allowances
    // (LOCAL_ALLOWANCES): a revoke and new invite never gives them back.
    removeWarning: (machine: string, cap: string, role: string, caps: readonly string[]) =>
      Object.prototype.hasOwnProperty.call(LOCAL_ALLOWANCES, cap)
        ? `This reduces what the parent may do on the machine. The machine keeps working. The panel cannot add a grant back: ${LOCAL_ALLOWANCES[cap]}`
        : `This reduces what the parent may do on the machine. The machine keeps working. The panel cannot add a grant back: to get this one back, ${grantBackSteps(machine, role, caps)}`,
  },
  common: {
    loading: 'Loading...',
    error: 'An error occurred',
    pageError: 'This page failed to show. Try again, or open another page.',
    retry: 'Retry',
    logout: 'Logout',
    back: 'Back',
  },
  copy: {
    copied: 'Copied',
    failed: 'Copying failed. The text is selected: press Ctrl+C (Cmd+C on a Mac) to copy it, or select it by hand.',
    selectAll: 'Select all',
  },
} as const