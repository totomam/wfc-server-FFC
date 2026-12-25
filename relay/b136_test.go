package relay

import (
	"testing"

	"wwfc/relay/gt2"
)

// A console that answers the relay's challenge wrongly is not accepted; the right answer after that still is.
func TestWrongChallengeResponse(t *testing.T) {
	RecordDir = ""
	r := registeredRelay()
	defer r.finishing.Wait()
	host := udp("198.51.100.1", 1)
	r.dispatch(natPing(3, 77, 0), host)
	out := r.dispatch(challengeFrom(r), host)
	f, ok := gt2.ParseControl(out[0].data, 0)
	if !ok || f.Type != gt2.TypeServerChallenge {
		t.Fatalf("no ServerChallenge: %x", out[0].data)
	}
	good := gt2.GetResponse(f.Payload[gt2.ChallengeLen:2*gt2.ChallengeLen], r.rng)
	bad := append([]byte(nil), good...)
	for i := range bad { // some characters are free, so all change
		bad[i] ^= 1
	}
	if gt2.CheckResponse(f.Payload[gt2.ChallengeLen:2*gt2.ChallengeLen], bad) {
		t.Fatal("the changed response passes the check itself")
	}
	r.dispatch(gt2.BuildReliable(0, gt2.TypeClientResponse, 1, 1, append(bad, "100\x00"...)), host)
	if l := r.links[host.String()]; l == nil || l.accepted {
		t.Fatal("accepted with a wrong response, or gone")
	}
	r.dispatch(gt2.BuildReliable(0, gt2.TypeClientResponse, 2, 1, append(good, "100\x00"...)), host)
	if l := r.links[host.String()]; l == nil || !l.accepted {
		t.Fatal("the right response was not accepted")
	}
}
