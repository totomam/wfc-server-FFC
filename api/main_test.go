package api

import (
	"sync"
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
//
// The callback stays registered for the rest of the test binary (logging has no unregister), and later tests' handlers
// fire these event types through logging.Event, which runs callbacks on their own goroutines - so the map is locked.
func TestFFCSelfRestoreEventsReachCallback(t *testing.T) {
	var mu sync.Mutex
	received := map[string]map[string]any{}
	logging.RegisterEventCallback(registeredEventTypes, func(eventType string, eventData map[string]any) {
		mu.Lock()
		received[eventType] = eventData
		mu.Unlock()
	})

	logging.EventSynced("ffc_self_restore", map[string]any{"old_profile_id": uint32(123456789), "profile_id": uint32(1900000777)})
	logging.EventSynced("ffc_self_restore_undo", map[string]any{"old_profile_id": uint32(123456789), "profile_id": uint32(1900000777)})
	logging.EventSynced("some_unrelated_event_type", map[string]any{"x": 1})

	mu.Lock()
	defer mu.Unlock()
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

// Code audit of release 2dcfbc3, tier 3 item 8: ffc_profile_id_mismatch (gpcm/login.go), ffc_new_profile_name_collision
// (database/login.go) and ffc_self_restore_rejected (ffc_restore_fc.go) must be in registeredEventTypes, or every
// one of those logging.Event calls is silently dropped - same bug class as R8 above.
func TestFFCAuditObservabilityEventsAreRegistered(t *testing.T) {
	for _, want := range []string{"ffc_profile_id_mismatch", "ffc_new_profile_name_collision", "ffc_self_restore_rejected",
		"ffc_self_restore_review", "ffc_restore_review_closed"} { // batch 12: restore mod review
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

// Batch 37: the local PvE events reach the events table.
func TestPVEEventsAreRegistered(t *testing.T) {
	for _, want := range []string{"pve_started", "pve_result"} {
		found := false
		for _, got := range registeredEventTypes {
			found = found || got == want
		}
		if !found {
			t.Fatalf("%q is not in registeredEventTypes", want)
		}
	}
}
