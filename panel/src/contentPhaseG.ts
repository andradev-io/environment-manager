// Phase G (G2) texts of the panel layout: the wordmark, the nav labels the
// owner chose in title case, the account area and the login card's new
// fields. The texts kept from before G stay in content.ts.
export const contentPhaseG = {
  wordmark: {
    base: 'envmgr',
    accent: '.admin',
  },
  nav: {
    machines: 'Machines',
    profiles: 'Profiles',
  },
  navLabel: 'Main',
  signedInAs: (username: string) => `signed in as ${username}`,
  login: {
    subtitle: 'Sign in to the parent hub',
    usernameLabel: 'Username',
    recoveryLabel: 'Recovery code',
    useRecovery: 'Use a recovery code',
    useTotp: 'Use a TOTP code',
    adminCreated: 'The admin was created. Sign in.',
  },
} as const
