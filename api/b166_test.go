package api

import (
	"net/http/httptest"
	"strings"
	"testing"
)

// Screen readers announce a status line only when its text changes: it starts empty and is never hidden.
func TestFFCErrorsStatusLine(t *testing.T) {
	rec := httptest.NewRecorder()
	HandleFFCErrorsPage(rec, httptest.NewRequest("GET", "/ffc/errors", nil))
	if !strings.Contains(rec.Body.String(), `<p id="none" class="mut" role="status"></p>`) || !strings.Contains(rec.Body.String(), "none.textContent=t") {
		t.Error("status line")
	}
}
