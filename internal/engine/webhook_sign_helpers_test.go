package engine_test

import "github.com/idristarwala/agent-factory/internal/auth"

func authSign(secret string, body []byte) string {
	return auth.SignWebhook(secret, "", body)
}

func authSignAt(secret, timestamp string, body []byte) string {
	return auth.SignWebhook(secret, timestamp, body)
}
