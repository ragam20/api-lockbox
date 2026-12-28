package domain

import (
	"crypto/sha256"
	"encoding/base64"
	"time"
)

type LegacyCredentials struct {
	AuthVerifier     string
	AuthVerifierSalt string
	UpdatedAt        *time.Time
}

func (c LegacyCredentials) Valid() bool {
	verifier, err := base64.StdEncoding.DecodeString(c.AuthVerifier)
	if err != nil || len(verifier) != sha256.Size {
		return false
	}
	salt, err := base64.StdEncoding.DecodeString(c.AuthVerifierSalt)
	return err == nil && len(salt) > 0
}

type User struct {
	ID                 int64
	Email              string
	Name               string
	PublicImgID        *string
	ImgURL             *string
	MasterKeySalt      string
	AuthVerifier       *string
	AuthVerifierSalt   *string
	RegistrationRecord []byte
	EmailVerified      bool
	UpdatedAt          time.Time
	CreatedAt          time.Time
}

type ArgonConfig struct {
	ID          int64
	UserID      int64
	Memory      uint32
	Iterations  uint32
	Parallelism uint32
}

type UserSession struct {
	ID               int64
	UserID           int64
	Device           string
	RefreshToken     string
	RefreshTokenHash string
	UserAgent        string
	IPAddress        string
	LastUsedAt       time.Time
	ExpiresAt        time.Time
	RevokeAt         *time.Time

	CreatedAt time.Time
	UpdatedAt time.Time
}
