package internal

import (
	"crypto/sha256"
	"encoding/hex"
)

func IsProduction(env string) bool {
	return env == "prod" || env == "production"
}

func HashString(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}
