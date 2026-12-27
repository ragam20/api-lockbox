package registration

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"lockbox/internal/app/auth"
	authapp "lockbox/internal/app/auth/application"
	authdomain "lockbox/internal/app/auth/domain"
	vaultdomain "lockbox/internal/app/vault/domain"

	"lockbox/internal/cache"
	dbtx "lockbox/internal/database/transaction"
	"lockbox/internal/http/response"
	"lockbox/internal/idgen"

	"github.com/bytemare/opaque"
	"gorm.io/gorm"
)

type Registration interface {
	Execute(ctx context.Context, input authapp.RegisterInput) (*authdomain.User, error)
}

type registration struct {
	txManager    dbtx.TransactionManager
	authRepo     authdomain.AuthRepository
	vaultRepo    vaultdomain.VaultRepository
	cache        cache.Store
	idGen        idgen.IDGenerator
	tokenManager auth.TokenManager
	opaqueServer *opaque.Server
}

func NewRegistration(
	txManager dbtx.TransactionManager,
	authRepo authdomain.AuthRepository,
	vaultRepo vaultdomain.VaultRepository,
	cache cache.Store,
	idGen idgen.IDGenerator,
	tokenManager auth.TokenManager,
	opaqueServer *opaque.Server,
) Registration {
	return &registration{
		txManager:    txManager,
		authRepo:     authRepo,
		vaultRepo:    vaultRepo,
		cache:        cache,
		idGen:        idGen,
		tokenManager: tokenManager,
		opaqueServer: opaqueServer,
	}
}

func (s *registration) Execute(ctx context.Context, input authapp.RegisterInput) (*authdomain.User, error) {
	input.Name = strings.TrimSpace(input.Name)
	input.Session = strings.TrimSpace(input.Session)

	if err := validateRegisterInput(input); err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	sessionKey := s.tokenManager.RegisterSessionKey(input.Session)
	userIDKey := s.tokenManager.RegisterUserIDKey(input.Session)
	sessionEmail, err := s.sessionValue(ctx, sessionKey)
	if err != nil {
		return nil, err
	}
	reservedID, err := s.sessionValue(ctx, userIDKey)
	if err != nil {
		return nil, err
	}

	// The decimal user ID must match the OPAQUE credential identifier used at registration start.
	userID, err := strconv.ParseInt(reservedID, 10, 64)
	if err != nil || userID <= 0 || strconv.FormatInt(userID, 10) != reservedID {
		return nil, response.InternalServerError("invalid registration user ID")
	}

	record, err := s.opaqueServer.Deserialize.RegistrationRecord(input.RegistrationRecord)
	if err != nil || record.ClientPublicKey.IsIdentity() {
		return nil, response.BadRequestError(auth.ErrValidation.Error(), "invalid OPAQUE registration record")
	}

	exists, err := s.authRepo.EmailExists(ctx, sessionEmail)
	if err != nil {
		return nil, response.InternalServerError("failed to check email")
	}
	if exists {
		return nil, response.NewAppErr(http.StatusConflict, auth.ErrEmailAlreadyExists.Error(), "email already registered")
	}

	user := authdomain.User{
		ID:                 userID,
		Email:              sessionEmail,
		Name:               input.Name,
		MasterKeySalt:      input.MasterKeySalt,
		RegistrationRecord: input.RegistrationRecord,
		EmailVerified:      true,
	}

	if err := s.txManager.WithinTransaction(ctx, func(tx *gorm.DB) error {
		authRepo := s.authRepo.WithTx(tx)
		vaultRepo := s.vaultRepo.WithTx(tx)

		if err := authRepo.CreateUser(ctx, user); err != nil {
			if errors.Is(err, gorm.ErrDuplicatedKey) {
				return auth.ErrEmailAlreadyExists
			}
			return err
		}

		argonConfig := vaultdomain.NewDefaultArgonConfig(s.idGen.NewID())
		if err := vaultRepo.CreateArgonConfig(ctx, argonConfig, user.ID); err != nil {
			return err
		}

		vaultData := vaultdomain.NewDefaultVault(s.idGen.NewID(), input.VaultKeySalt)
		return vaultRepo.CreateVault(ctx, vaultData, user.ID)
	}); err != nil {
		if errors.Is(err, auth.ErrEmailAlreadyExists) {
			return nil, response.NewAppErr(http.StatusConflict, auth.ErrEmailAlreadyExists.Error(), "email already registered")
		}
		return nil, response.NewAppErr(http.StatusInternalServerError, auth.ErrFailedRegister.Error(), "failed to register")
	}

	_ = s.cache.Del(ctx, sessionKey, userIDKey)

	return &user, nil
}

func (s *registration) sessionValue(ctx context.Context, key string) (string, error) {
	value, err := s.cache.Get(ctx, key)
	if cache.IsMiss(err) {
		return "", response.BadRequestError(auth.ErrSessionExpired.Error(), "register session is invalid or expired")
	}
	if err != nil || strings.TrimSpace(value) == "" {
		return "", response.InternalServerError("failed to read registration session")
	}
	return value, nil
}

func validateRegisterInput(input authapp.RegisterInput) error {
	if input.Session == "" {
		return response.BadRequestError(auth.ErrSessionRequired.Error(), "register session is required")
	}
	if input.Name == "" {
		return response.BadRequestError(auth.ErrFieldNameRequired.Error(), "name is required")
	}

	base64Fields := map[string]string{
		"masterKeySalt": input.MasterKeySalt,
		"vaultKeySalt":  input.VaultKeySalt,
	}
	for field, value := range base64Fields {
		if !isBase64(value) {
			return response.BadRequestError(auth.ErrValidation.Error(), fmt.Sprintf("%s must be a valid base64 string", field))
		}
	}

	return nil
}

func isBase64(value string) bool {
	value = strings.TrimSpace(value)
	if value == "" {
		return false
	}

	encodings := []*base64.Encoding{
		base64.StdEncoding,
		base64.RawStdEncoding,
		base64.URLEncoding,
		base64.RawURLEncoding,
	}

	for _, encoding := range encodings {
		if _, err := encoding.DecodeString(value); err == nil {
			return true
		}
	}

	return false
}
