package logging

import "testing"

func TestWebhookHasATimeout(t *testing.T) {
	if webhookClient.Timeout <= 0 || webhookClient.Timeout.Seconds() > 30 {
		t.Error(webhookClient.Timeout)
	}
}
