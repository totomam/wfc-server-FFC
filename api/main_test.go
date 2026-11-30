package api

import (
	"testing"
	"wwfc/logging"
)

// R8 (audit 2026-11-30): logging.Event only reaches a registered callback for types actually passed to
// RegisterEventCallback (what db.RegisterEvents wraps) - a type missing from that list is silently dropped, never
// stored in the events table. ffc_self_restore/ffc_self_restore_undo were missing from registeredEventTypes
// (what StartServer passes to db.RegisterEvents) entirely.
func TestFFCSelfRestoreEventsAreRegistered(t *testing.T) {
	for _, want := range []string{"ffc_self_restore", "ffc_self_restore_undo"} {
		found := false
		for _, got := range registeredEventTypes {
			if got == want {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("%q is not in registeredEventTypes, so logging.Event for it is silently dropped: %v", want, registeredEventTypes)
		}
	}
}

// Drives the real logging.RegisterEventCallback/EventSynced dispatch with exactly the list StartServer uses, to
// confirm a logging.Event call for these types actually reaches a registered callback rather than just checking
// list membership.
func TestFFCSelfRestoreEventsReachCallback(t *testing.T) {
	received := map[string]map[string]any{}
	logging.RegisterEventCallback(registeredEventTypes, func(eventType string, eventData map[string]any) {
		received[eventType] = eventData
	})

	logging.EventSynced("ffc_self_restore", map[string]any{"old_profile_id": uint32(123456789), "profile_id": uint32(1000000777)})
	logging.EventSynced("ffc_self_restore_undo", map[string]any{"old_profile_id": uint32(123456789), "profile_id": uint32(1000000777)})
	logging.EventSynced("some_unrelated_event_type", map[string]any{"x": 1})

	if _, ok := received["ffc_self_restore"]; !ok {
		t.Fatal("ffc_self_restore did not reach the registered callback")
	}
	if _, ok := received["ffc_self_restore_undo"]; !ok {
		t.Fatal("ffc_self_restore_undo did not reach the registered callback")
	}
	if _, ok := received["some_unrelated_event_type"]; ok {
		t.Fatal("an unregistered event type reached the callback - the test's own filtering is broken")
	}
}
