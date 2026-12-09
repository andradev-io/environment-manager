export const content = {
  app: {
    title: 'ENVMGR ADMIN',
  },
  login: {
    title: 'ENVMGR ADMIN',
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
    hostsBlock: 'Managed Hosts Block',
    appliedProfile: (name: string) => `Applied: ${name}`,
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
  // for a while, as a 429.
  totp: {
    invalid: 'Wrong or already used code (invalid TOTP code). Each code works once: wait for the next one and try again.',
    lockedOut: 'Too many wrong codes (invalid TOTP code). Wait a minute, then try again with a new code.',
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
    notGranted: 'Hosts editing is not granted for this machine. Re-invite it with `envmgr parent invite --allow-hosts` to enable it.',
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
    removeWarning: 'This reduces what the parent may do on the machine. The machine keeps working; the grant is gone until it is granted again at the machine. Adding a grant back requires the machine\'s owner — it cannot be done from the panel.',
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