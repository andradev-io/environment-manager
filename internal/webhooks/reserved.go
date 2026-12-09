package webhooks

// reservedEvents are the events a subscription may list although nothing
// emits them yet: they belong to later phases (remote dotfiles, package
// requests). The change that starts emitting one removes it from here;
// TestReservedEventsAreNotEmitted fails while an emitted event is still
// listed, and TestEmittedEventsHaveAnEmitter while a listed one is not.
var reservedEvents = map[string]bool{
	"dotfiles.changed":   true,
	"packages.requested": true,
	"packages.approved":  true,
	"packages.finished":  true,
	"packages.failed":    true,
}

// Reserved reports whether event is accepted in subscriptions but not emitted
// yet.
func Reserved(event string) bool { return reservedEvents[event] }

// EmittedEvents returns the events the hub emits today, in the order of
// Events.
func EmittedEvents() []string { return filterEvents(false) }

// ReservedEvents returns the events a subscription accepts that nothing emits
// yet, in the order of Events.
func ReservedEvents() []string { return filterEvents(true) }

func filterEvents(reserved bool) []string {
	out := make([]string, 0, len(Events))
	for _, e := range Events {
		if Reserved(e) == reserved {
			out = append(out, e)
		}
	}
	return out
}
