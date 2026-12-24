export const TOKEN_SCOPES = ['read', 'profiles:write', 'hosts:write', 'dotfiles:write', 'packages:request', 'webhooks:admin'] as const

export type TokenScope = (typeof TOKEN_SCOPES)[number]

// WEBHOOK_EVENTS are the events the hub emits, in the order of Events in
// internal/webhooks; the packages events (phase F) come from the request
// reports of a machine. TestPanelOffersTheEmittedEvents (internal/webhooks)
// reads the list between its brackets as quoted strings: keep one quoted
// event per entry there, and no comment and no quote character inside them.
export const WEBHOOK_EVENTS = [
  'machine.online',
  'machine.offline',
  'machine.inventory_changed',
  'profile.changed',
  'hosts.changed',
  'operation.failed',
  'admin.login_failed',
  'admin.created',
  'dotfiles.changed',
  'packages.requested',
  'packages.approved',
  'packages.finished',
  'packages.failed',
] as const

export type WebhookEvent = (typeof WEBHOOK_EVENTS)[number]

const NAME_RULE = '1 to 64 characters: letters, digits, dot, underscore or dash, starting with a letter or digit.'

export const contentPhaseD = {
  nav: {
    tokens: 'Tokens',
    webhooks: 'Webhooks',
  },
  tokens: {
    title: 'API TOKENS',
    createButton: 'New token',
    empty: 'No API tokens yet. Create one to let scripts and automations call the panel API.',
    columnName: 'Name',
    columnPrefix: 'Prefix',
    columnScopes: 'Scopes',
    columnCreated: 'Created',
    columnExpires: 'Expires',
    columnLastUsed: 'Last used',
    columnActions: '',
    lastUsedNever: 'never',
    revokeButton: 'Revoke',
    // Accessible name of a token row's Revoke button: the visible text plus
    // the token, so each row's button is told apart.
    revokeLabel: (name: string) => `Revoke token ${name}`,
    revokeConfirmTitle: (name: string) => `Revoke token ${name}`,
    revokeConfirmMessage: (name: string) => `Revoke token ${name}? Requests using it fail immediately. This cannot be undone.`,
    dialogTitle: 'New API token',
    nameLabel: 'Name',
    nameRule: NAME_RULE,
    scopesLabel: 'Scopes',
    expiryLabel: 'Expires',
    expiry30: '30 days',
    expiry90: '90 days',
    expiry365: '365 days',
    expiryDate: 'Custom date',
    expiryDateHelper: 'ISO date, e.g. 2027-03-01: valid through that day (UTC), at most 366 days ahead',
    expiryRequired: 'Expiry is required: tokens always expire.',
    totpHelper: 'Creating a token asks for a fresh TOTP code.',
    saveButton: 'Create',
    createdTitle: 'Token created — copy it now',
    createdWarning: 'This token is shown once and never again. Store it somewhere safe before closing this dialog.',
    // The only way out of the show-once dialog: it closes, it applies nothing.
    createdCloseButton: 'Done, I have copied it',
    createdError: 'Token creation failed',
    revokeError: 'Token revocation failed',
  },
  webhooks: {
    title: 'WEBHOOKS',
    createButton: 'New subscription',
    empty: 'No webhook subscriptions yet. Create one to receive signed events from the parent.',
    nameLabel: 'Name',
    nameRule: NAME_RULE,
    urlLabel: 'URL',
    urlHelper: 'HTTPS only; plain HTTP is allowed only to loopback targets.',
    eventsLabel: 'Events',
    saveButton: 'Create',
    dialogTitle: 'New webhook subscription',
    deleteButton: 'Delete',
    deliveriesButton: 'Deliveries',
    // Accessible names of a subscription card's Deliveries and Delete
    // buttons: the visible text plus the subscription, so each card's
    // buttons are told apart.
    deliveriesLabel: (name: string) => `Deliveries for ${name}`,
    deleteLabel: (name: string) => `Delete subscription ${name}`,
    deleteConfirmTitle: (name: string) => `Delete subscription ${name}`,
    deleteConfirmMessage: (name: string) => `Delete subscription ${name}? Its deliveries stop and its signing secret becomes useless. This cannot be undone.`,
    createdTitle: 'Subscription created — copy the signing secret now',
    createdWarning: 'This signing secret is shown once and never again. Receivers use it to verify the X-Envmgr-Signature header.',
    // The only way out of the show-once dialog: it closes, it applies nothing.
    createdCloseButton: 'Done, I have copied it',
    deliveriesDialogTitle: (name: string) => `Deliveries for ${name}`,
    deliveriesEmpty: 'No delivery attempts recorded for this subscription yet.',
    columnEvent: 'Event',
    columnAttempts: 'Attempts',
    columnStatus: 'Status',
    columnHttpStatus: 'HTTP',
    columnLastError: 'Last error',
    columnTime: 'Last attempt',
    columnActions: '',
    nextRetry: (time: string) => `next attempt ${time}`,
    resendOf: (id: string) => `sent again from ${id}`,
    sendAgainButton: 'Send again',
    // Accessible name of a row's Send again button: the visible text plus
    // the delivery it sends, so the rows' buttons are told apart.
    sendAgainLabel: (event: string, id: string) => `Send again ${event} delivery ${id}`,
    sendAgainQueued: (id: string) =>
      `Queued as a new delivery${id ? ` (${id})` : ''}. It shows up here after its first attempt; use Refresh to see it.`,
    refreshButton: 'Refresh',
    closeButton: 'Close',
    // Accessible name of the close button of the Send again notice, which
    // shows next to the dialog's own Close button: "Close" plus what it
    // closes.
    sendAgainNoticeCloseLabel: 'Close send again notice',
    createError: 'Subscription creation failed',
    deleteError: 'Subscription deletion failed',
    deliveriesError: 'Deliveries failed to load',
    resendError: 'Send again failed',
  },
} as const
