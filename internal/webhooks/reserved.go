package webhooks

import "strings"

// reservedEvents are the events a subscription may list although nothing
// emits them yet: they belong to a later phase (package requests, phase F;
// dotfiles.changed left this list when phase E began to emit it). The
// change that starts emitting one removes it from here;
// TestReservedEventsAreNotEmitted fails while an emitted event is still
// listed, and TestEmittedEventsHaveAnEmitter while a listed one is not.
var reservedEvents = map[string]bool{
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

// EventChoices names every event a subscription accepts, in the order of
// Events: the emitted ones, then the reserved ones after "; not emitted yet: ",
// since nothing emits those yet. It is the one list behind the store's errors
// (and so the HTTP API's 400 answers) and the CLI's --event help and errors.
func EventChoices() string {
	text := strings.Join(EmittedEvents(), ", ")
	if reserved := ReservedEvents(); len(reserved) > 0 {
		text += "; not emitted yet: " + strings.Join(reserved, ", ")
	}
	return text
}

func filterEvents(reserved bool) []string {
	out := make([]string, 0, len(Events))
	for _, e := range Events {
		if Reserved(e) == reserved {
			out = append(out, e)
		}
	}
	return out
}
