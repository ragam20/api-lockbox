package entity

import (
	"time"

	"lockbox/internal/app/auth/domain"
)

type UserEntity struct {
	ID int64 `gorm:"primaryKey"`

	Name          string `gorm:"size:255;not null"`
	Email         string `gorm:"size:255;not null;uniqueIndex"`
	EmailVerified bool
	PublicImgID   *string
	ImgURL        *string

	MasterKeySalt string `gorm:"type:text;not null"`

	AuthVerifier     *string `gorm:"type:text"`
	AuthVerifierSalt *string `gorm:"type:text"`

	RegistrationRecord []byte `gorm:"type:bytea"`

	CreatedAt time.Time
	UpdatedAt time.Time
}

func (UserEntity) TableName() string {
	return "users"
}

func (e UserEntity) ToDomainUser() domain.User {
	return domain.User{
		ID:                 e.ID,
		Name:               e.Name,
		Email:              e.Email,
		EmailVerified:      e.EmailVerified,
		PublicImgID:        e.PublicImgID,
		ImgURL:             e.ImgURL,
		MasterKeySalt:      e.MasterKeySalt,
		AuthVerifier:       e.AuthVerifier,
		AuthVerifierSalt:   e.AuthVerifierSalt,
		RegistrationRecord: e.RegistrationRecord,
		CreatedAt:          e.CreatedAt,
		UpdatedAt:          e.UpdatedAt,
	}
}
