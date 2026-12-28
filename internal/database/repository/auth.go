package repository

import (
	"context"
	"errors"
	"time"

	"lockbox/internal/app/auth"
	"lockbox/internal/app/auth/domain"
	"lockbox/internal/database/entity"

	"gorm.io/gorm"
)

type authRepository struct {
	BaseRepository
}

func NewAuthRepository(db *gorm.DB) domain.AuthRepository {
	return &authRepository{BaseRepository: NewBaseRepository(db)}
}

func (r *authRepository) WithTx(tx *gorm.DB) domain.AuthRepository {
	return &authRepository{BaseRepository: NewBaseRepository(tx)}
}

func (r *authRepository) GetRegistrationRecord(ctx context.Context, userID int64) ([]byte, error) {
	var e entity.UserEntity
	if err := r.DB(ctx).
		Select("registration_record").
		Where("id = ?", userID).
		Take(&e).Error; err != nil {
		return nil, err
	}

	return e.RegistrationRecord, nil
}

func (r *authRepository) GetLegacyCredentials(ctx context.Context, userID int64) (domain.LegacyCredentials, error) {
	var credentials domain.LegacyCredentials
	err := r.DB(ctx).Model(&entity.UserEntity{}).
		Select("auth_verifier", "auth_verifier_salt", "updated_at").
		Where("id = ? AND registration_record IS NULL", userID).
		Take(&credentials).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return domain.LegacyCredentials{}, auth.ErrMigrationConflict
	}
	return credentials, err
}

func (r *authRepository) MigrateCredentials(ctx context.Context, userID int64, version *time.Time, record []byte) error {
	result := r.DB(ctx).Model(&entity.UserEntity{}).
		Where("id = ? AND registration_record IS NULL", userID).
		Where("auth_verifier IS NOT NULL AND auth_verifier_salt IS NOT NULL").
		Where("updated_at IS NOT DISTINCT FROM ?", version).
		Updates(map[string]any{
			"registration_record": record,
			"auth_verifier":       nil,
			"auth_verifier_salt":  nil,
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return auth.ErrMigrationConflict
	}
	return nil
}

func (r *authRepository) UpdateAuthVerifier(ctx context.Context, authVerifier string, userID int64) error {
	result := r.DB(ctx).
		Model(&entity.UserEntity{}).
		Where("id = ?", userID).
		Update("auth_verifier", authVerifier)

	if result.Error != nil {
		return result.Error
	}

	if result.RowsAffected == 0 {
		return auth.ErrUserNotFound
	}

	return nil
}

func (r *authRepository) EmailExists(ctx context.Context, email string) (bool, error) {
	var count int64
	if err := r.DB(ctx).
		Model(&entity.UserEntity{}).
		Where("email = ?", email).
		Count(&count).Error; err != nil {
		return false, err
	}

	return count > 0, nil
}

func (r *authRepository) GetByEmail(ctx context.Context, email string) (domain.User, error) {
	var e entity.UserEntity
	if err := r.DB(ctx).Where("email = ?", email).First(&e).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return domain.User{}, auth.ErrUserNotFound
		}
		return domain.User{}, err
	}

	return e.ToDomainUser(), nil
}

func (r *authRepository) CreateUser(ctx context.Context, user domain.User) error {
	userEntity := entity.UserEntity{
		ID:                 user.ID,
		Name:               user.Name,
		Email:              user.Email,
		EmailVerified:      user.EmailVerified,
		MasterKeySalt:      user.MasterKeySalt,
		AuthVerifier:       user.AuthVerifier,
		AuthVerifierSalt:   user.AuthVerifierSalt,
		RegistrationRecord: user.RegistrationRecord,
	}

	return r.DB(ctx).Create(&userEntity).Error
}

func (r *authRepository) RevokeSession(ctx context.Context, userID int64, tokenHash string) error {
	result := r.DB(ctx).Model(&entity.UserSessionEntity{}).Where("refresh_token_hash = ? AND user_id = ?", tokenHash, userID).
		Updates(map[string]any{
			"revoke_at": time.Now(),
		})

	if result.Error != nil {
		return result.Error
	}

	if result.RowsAffected == 0 {
		return auth.ErrTokenNotFound
	}

	return nil
}

func (r *authRepository) CreateSession(ctx context.Context, userID int64, userSession domain.UserSession) error {
	e := entity.UserSessionEntity{
		ID:               userSession.ID,
		UserID:           userID,
		Device:           userSession.Device,
		RefreshTokenHash: userSession.RefreshTokenHash,
		UserAgent:        userSession.UserAgent,
		IPAddress:        userSession.IPAddress,
		ExpiresAt:        userSession.ExpiresAt,
		LastUsedAt:       userSession.LastUsedAt,
	}

	if err := r.DB(ctx).Create(&e).Error; err != nil {
		return err
	}

	return nil
}

func (r *authRepository) GetSessionByRefreshTokenHash(ctx context.Context, refreshTokenHash string) (domain.UserSession, error) {
	var e entity.UserSessionEntity
	if err := r.DB(ctx).Where("refresh_token_hash = ?", refreshTokenHash).First(&e).Error; err != nil {
		return domain.UserSession{}, err
	}

	return domain.UserSession{
		ID:               e.ID,
		UserID:           e.UserID,
		Device:           e.Device,
		RefreshTokenHash: e.RefreshTokenHash,
		UserAgent:        e.UserAgent,
		IPAddress:        e.IPAddress,
		LastUsedAt:       e.LastUsedAt,
		ExpiresAt:        e.ExpiresAt,
		RevokeAt:         e.RevokeAt,
		CreatedAt:        e.CreatedAt,
		UpdatedAt:        e.UpdatedAt,
	}, nil
}

func (r *authRepository) UpdateRefreshToken(ctx context.Context, sessionID int64, oldRefreshTokenHash string, newRefreshTokenHash string, expiresAt time.Time, lastUsedAt time.Time) error {
	result := r.DB(ctx).
		Model(&entity.UserSessionEntity{}).
		Where("id = ? AND refresh_token_hash = ?", sessionID, oldRefreshTokenHash).
		Updates(map[string]any{
			"refresh_token_hash": newRefreshTokenHash,
			"expires_at":         expiresAt,
			"last_used_at":       lastUsedAt,
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}

	return nil
}
