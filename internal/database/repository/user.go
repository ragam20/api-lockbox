package repository

import (
	"context"
	"errors"

	"lockbox/internal/app/auth"
	"lockbox/internal/app/user"
	userdomain "lockbox/internal/app/user/domain"
	"lockbox/internal/database/entity"

	"github.com/bytemare/opaque"
	"gorm.io/gorm"
)

type userRepository struct {
	BaseRepository
	decoder *opaque.Deserializer
}

func NewUserRepository(db *gorm.DB, server *opaque.Server) userdomain.UserRepository {
	return &userRepository{BaseRepository: NewBaseRepository(db), decoder: server.Deserialize}
}

func (r *userRepository) RemoveAvatar(ctx context.Context, usr userdomain.User) error {
	result := r.DB(ctx).Model(&entity.UserEntity{}).Where("id = ?", usr.ID).
		Updates(map[string]any{
			"img_url":       usr.ImgURL,
			"public_img_id": usr.PublicImgID,
		})

	if result.Error != nil {
		return result.Error
	}

	if result.RowsAffected == 0 {
		return user.ErrUserNotFound
	}

	return nil
}

func (r *userRepository) UpdateProfile(ctx context.Context, usr userdomain.User) error {
	result := r.DB(ctx).Model(&entity.UserEntity{}).Where("id = ?", usr.ID).Updates(map[string]any{
		"name": usr.Name,
	})

	if result.Error != nil {
		return result.Error
	}

	if result.RowsAffected == 0 {
		return user.ErrUserNotFound
	}

	return nil
}

func (r *userRepository) UpdateAvatar(ctx context.Context, usr userdomain.User) error {
	result := r.DB(ctx).Model(&entity.UserEntity{}).Where("id = ?", usr.ID).Updates(map[string]any{
		"public_img_id": usr.PublicImgID,
		"img_url":       usr.ImgURL,
	})

	if result.Error != nil {
		return result.Error
	}

	if result.RowsAffected == 0 {
		return user.ErrUserNotFound
	}

	return nil
}

func (r *userRepository) GetUser(ctx context.Context, userID int64) (userdomain.User, error) {
	var e entity.UserEntity
	if err := r.DB(ctx).Where("id = ?", userID).First(&e).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return userdomain.User{}, user.ErrUserNotFound
		}
		return userdomain.User{}, err
	}

	method, err := auth.CredentialMethod(r.decoder, e.ToDomainUser())
	if err != nil {
		return userdomain.User{}, err
	}
	var authVerifierSalt string
	if method == "legacy" {
		authVerifierSalt = *e.AuthVerifierSalt
	}

	return userdomain.User{
		ID:               e.ID,
		Name:             e.Name,
		PublicImgID:      e.PublicImgID,
		ImgURL:           e.ImgURL,
		Email:            e.Email,
		EmailVerified:    e.EmailVerified,
		AuthMethod:       method,
		AuthVerifierSalt: authVerifierSalt,
		MasterKeySalt:    e.MasterKeySalt,
		CreatedAt:        e.CreatedAt,
		UpdatedAt:        e.UpdatedAt,
	}, nil
}
