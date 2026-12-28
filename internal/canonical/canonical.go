package canonical

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
)

func JSON(v any) ([]byte, error) {
	return json.Marshal(v)
}

func Hash(v any) (string, error) {
	b, err := JSON(v)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}
