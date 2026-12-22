// Texts of the first-run setup page (phase G, G4; design note 15.10).

const ADMIN_INIT = 'envmgr parent admin init'
const SERVE = 'envmgr parent serve'

export const contentSetup = {
  title: 'Create the admin account',
  startOver: 'Start over',
  tryAgain: 'Try again',
  signIn: 'Sign in',
  code: {
    intro: `Enter the setup code that ${SERVE} printed when it started. In Docker: docker logs <container>.`,
    label: 'Setup code',
    submit: 'Continue',
    exposed: 'This hub is reachable from the network. Anyone with the setup code can create the admin until you finish.',
    sessionEnded: 'This setup session ended. Enter the setup code again.',
  },
  account: {
    usernameLabel: 'Username',
    // The hub's username rule text (design note 2.1), word for word.
    usernameHelp: "username must be 1-32 characters: a lower-case letter, then lower-case letters, digits, '.', '_' or '-'",
    passwordLabel: 'Password',
    confirmLabel: 'Confirm password',
    mismatch: 'The passwords do not match.',
    submit: 'Continue',
  },
  verify: {
    intro: 'Scan this QR code with your authenticator app, or type the secret into it.',
    qrLabel: 'QR code for your authenticator app',
    qrUnreadable: 'The QR code could not be drawn. Type the secret into your authenticator app instead.',
    secretLabel: 'Secret',
    copy: 'Copy',
    copied: 'Copied',
    copyFailed: 'Copying failed; select the text and copy it by hand.',
    openInApp: 'Open in authenticator app',
    rescanWarning: 'If you scanned another code during this setup, delete that entry: only this one will work.',
    codeLabel: '6-digit code',
    wrongCode: 'That code is not right. Check the code in your authenticator app and try again.',
    submit: 'Verify',
    back: 'Back',
  },
  codes: {
    intro: 'Recovery codes. Each one works once instead of a TOTP code. They are shown only now: save them somewhere safe.',
    listLabel: 'Recovery codes',
    copyAll: 'Copy all',
    notShown: 'The recovery codes are shown only once and this page was reloaded. Show a new set to save it.',
    saved: 'I saved these recovery codes',
    finish: 'Finish',
    newCodes: 'Show new codes',
  },
  refusal: {
    expired: `The setup code expired. Restart ${SERVE} to get a new one, or create the admin with ${ADMIN_INIT}.`,
    disabled: `The setup code was disabled after too many wrong attempts. Restart ${SERVE} to get a new one, or create the admin with ${ADMIN_INIT}.`,
    off: `The setup page is turned off on this hub. Create the admin with ${ADMIN_INIT}.`,
    locked: (minutes: number) => `Too many wrong setup codes. Try again in ${minutes} ${minutes === 1 ? 'minute' : 'minutes'}, or create the admin with ${ADMIN_INIT}.`,
    adminExists: 'An admin already exists. If you did not just create it, someone else finished the setup first: stop the hub now.',
    failed: "Setup failed. Check the hub's log.",
  },
} as const
