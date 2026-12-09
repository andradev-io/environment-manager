// HUB_AUDIT_OPS lists every op the hub writes to the audit log, exactly as
// the handlers in internal/web record them (`Op: "..."` and the fan-out ops
// passed to runFanout; the same list is in .claude/docs/admin-panel.md, "Audit
// log"). Audit fixtures said to be "as the hub writes them" use only these.
export const HUB_AUDIT_OPS: readonly string[] = [
	'profiles.put',
	'profiles.set',
	'profiles.unset',
	'profiles.delete',
	'profiles.reveal',
	'hosts.add',
	'hosts.remove',
	'hosts.group.enable',
	'hosts.group.disable',
	'hosts.apply-profile',
	'hosts.unapply',
	'grants.remove',
	'tags.set',
	'templates.create',
	'templates.put',
	'templates.delete',
	'fanout.set',
	'fanout.unset',
	'fanout.delete',
	'fanout.put',
	'tokens.create',
	'tokens.revoke',
	'webhooks.subscription.create',
	'webhooks.subscription.delete',
	'webhooks.delivery.resend',
	'dotfiles.pull',
	'dotfiles.link',
	'dotfiles.unlink',
]
