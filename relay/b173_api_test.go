package relay_test

import (
	"net/http"

	"wwfc/api"
	"wwfc/relay"
)

// The tests in package relay cannot import api (it imports relay); this file, in the same test program, hands them the handler.
func init() {
	api.PlayBadWord = func(w string) (bool, error) { return w == "badword", nil }
	mux := http.NewServeMux()
	mux.HandleFunc("/ffc/play", api.HandleFFCPlayPage)
	mux.HandleFunc("/api/ffc/play", api.HandleFFCPlay)
	relay.PlayHandlerForTest = mux
}
