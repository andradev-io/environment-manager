package remote

import (
	"errors"
	"time"
)

// ErrNoInviteAddr means the hub has no address a child could dial, so it can
// make no invite itself.
var ErrNoInviteAddr = errors.New("the hub has no address machines can dial; start it with `envmgr parent serve --addr-public <host>:<port>`")

// inviteTarget is what every invite the hub makes itself carries: where the
// child dials and the certificate it pins.
type inviteTarget struct {
	addr        string
	fingerprint string
}

// SetInviteTarget sets the address and the certificate fingerprint new
// invites carry. StartHub calls it once the listen address is known.
func (h *Hub) SetInviteTarget(addr, fingerprint string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.invite = inviteTarget{addr: addr, fingerprint: fingerprint}
}

// inviteTo returns the target of new invites, or ErrNoInviteAddr when a child
// could not dial it.
func (h *Hub) inviteTo() (inviteTarget, error) {
	if h == nil {
		return inviteTarget{}, ErrNoInviteAddr
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if ValidAddress(h.invite.addr) != nil || IsUnspecifiedAddr(h.invite.addr) {
		return inviteTarget{}, ErrNoInviteAddr
	}
	return h.invite, nil
}

// InviteAddr returns the host:port new invites tell a child to dial, or
// ErrNoInviteAddr.
func (h *Hub) InviteAddr() (string, error) {
	t, err := h.inviteTo()
	return t.addr, err
}

// CreateJoinCode stores a single-use invite and returns its join code, which
// carries the hub's own address and certificate (see the CreateJoinCode
// function).
func (h *Hub) CreateJoinCode(name string, role Role, ttl time.Duration, caps ...string) (string, Invite, error) {
	t, err := h.inviteTo()
	if err != nil {
		return "", Invite{}, err
	}
	return CreateJoinCode(h.state, t.fingerprint, t.addr, name, role, ttl, caps...)
}
