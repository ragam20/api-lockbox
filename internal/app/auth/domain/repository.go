package domain

import (
	"context"
	"time"

	"gorm.io/gorm"
)

type AuthRepository interface {
	WithTx(tx *gorm.DB) AuthRepository
	UpdateAuthVerifier(ctx context.Context, authVerifer string, userID int64) error
	GetRegistrationRecord(ctx context.Context, userID int64) ([]byte, error)
	GetLegacyCredentials(ctx context.Context, userID int64) (LegacyCredentials, error)
	MigrateCredentials(ctx context.Context, userID int64, version *time.Time, record []byte) error
	GetByEmail(ctx context.Context, email string) (User, error)
	EmailExists(ctx context.Context, email string) (bool, error)
	CreateUser(ctx context.Context, user User) error
	RevokeSession(ctx context.Context, userID int64, tokenHash string) error
	CreateSession(ctx context.Context, userID int64, userSession UserSession) error
	GetSessionByRefreshTokenHash(ctx context.Context, refreshTokenHash string) (UserSession, error)
	UpdateRefreshToken(ctx context.Context, sessionID int64, oldRefreshTokenHash string, newRefreshTokenHash string, expiresAt time.Time, lastUsedAt time.Time) error
}
