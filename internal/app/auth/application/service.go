package application

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"lockbox/internal"
	"lockbox/internal/app/auth"
	"lockbox/internal/app/auth/domain"
	"lockbox/internal/cache"
	"lockbox/internal/config"
	dbtx "lockbox/internal/database/transaction"
	"lockbox/internal/http/response"
	"lockbox/internal/idgen"
	"lockbox/internal/smtp"

	"github.com/bytemare/opaque"
	"gorm.io/gorm"
)

const (
	verificationTokenTTL    = 10 * time.Minute
	registerSessionTTL      = 5 * time.Minute
	otpTTL                  = 1*time.Minute + (10 * time.Second)
	externalResourceTimeout = 5 * time.Second

	otpDigits           = 6
	otpExpiresInSeconds = 60
	tokenByteSize       = 32

	unlockIDPrefix = "unlock_id"
	unlockIDTTL    = 1*time.Minute + (30 * time.Second)
)

type (
	AuthService interface {
		RegistrationStart(ctx context.Context, session string, registerRequest []byte) (response.RegistrationStartResponse, error)
		RequestOTP(ctx context.Context, email string) (response.RequestOTPResponse, error)
		VerifyOTP(ctx context.Context, input VerifyOTPInput) (response.VerifyOTPResponse, error)
		UnlockStart(ctx context.Context, userID int64, unlockRequest []byte) (response.UnlockStartResponse, error)
		UnlockFinish(ctx context.Context, userID int64, unlockID string, finishLoginRequest []byte) (bool, error)
		Logout(ctx context.Context, userID int64, token string)
		RefreshToken(ctx context.Context, refreshToken string) (response.TokenResponse, error)
		GetRegisterSession(ctx context.Context, session string) (response.RegisterSessionResponse, error)
		SendVerifyLink(ctx context.Context, input SendVerificationLinkInput) error
		VerifyEmail(ctx context.Context, token string) (string, error)
	}
	authService struct {
		txManager    dbtx.TransactionManager
		authRepo     domain.AuthRepository
		cache        cache.Store
		mail         smtp.MailService
		appCfg       *config.AppConfig
		jwtCfg       *config.JWTConfig
		idGen        idgen.IDGenerator
		tokenManager auth.TokenManager
		opaqueServer *opaque.Server
	}
)

func NewAuthService(
	txManager dbtx.TransactionManager,
	authRepo domain.AuthRepository,
	cache cache.Store,
	mail smtp.MailService,
	appCfg *config.AppConfig,
	jwtCfg *config.JWTConfig,
	idGen idgen.IDGenerator,
	tokenManager auth.TokenManager,
	opaqueServer *opaque.Server,
) AuthService {
	return &authService{
		txManager:    txManager,
		authRepo:     authRepo,
		cache:        cache,
		mail:         mail,
		appCfg:       appCfg,
		jwtCfg:       jwtCfg,
		idGen:        idGen,
		tokenManager: tokenManager,
		opaqueServer: opaqueServer,
	}
}

func (s *authService) UnlockStart(ctx context.Context, userID int64, unlockRequest []byte) (response.UnlockStartResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, externalResourceTimeout)
	defer cancel()

	ke1, err := s.opaqueServer.Deserialize.KE1(unlockRequest)
	if err != nil {
		return response.UnlockStartResponse{}, response.BadRequestError(auth.ErrValidation.Error(), "invalid OPAQUE login request")
	}

	registrationRecord, err := s.authRepo.GetRegistrationRecord(ctx, userID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return response.UnlockStartResponse{}, response.NotFoundError(
				auth.ErrUserNotFound.Error(), "user not found",
			)
		}
		return response.UnlockStartResponse{}, response.InternalServerError("failed to get registration record")
	}

	if len(registrationRecord) == 0 {
		return response.UnlockStartResponse{}, response.BadRequestError(
			auth.ErrInvalidCredential.Error(), "invalid credentials",
		)
	}

	record, err := s.opaqueServer.Deserialize.RegistrationRecord(registrationRecord)
	if err != nil {
		return response.UnlockStartResponse{}, response.InternalServerError("invalid OPAQUE registration record")
	}

	userIDStr := strconv.FormatInt(userID, 10)

	clientRecord := &opaque.ClientRecord{
		RegistrationRecord:   record,
		CredentialIdentifier: []byte(userIDStr),
	}

	ke2, output, err := s.opaqueServer.GenerateKE2(ke1, clientRecord)
	if err != nil {
		return response.UnlockStartResponse{}, response.InternalServerError(
			"failed to generate OPAQUE KE2",
		)
	}

	unlockID, err := s.tokenManager.GenerateSecureToken(tokenByteSize)
	if err != nil {
		return response.UnlockStartResponse{}, response.InternalServerError(
			"failed to generate unlock ID",
		)
	}

	key := unlockCacheKey(userID, unlockID)
	value := base64.StdEncoding.EncodeToString(output.ClientMAC)

	if err := s.cache.Set(ctx, key, value, unlockIDTTL); err != nil {
		return response.UnlockStartResponse{}, response.InternalServerError("failed to save unlock state")
	}

	return response.UnlockStartResponse{
		UnlockID:      unlockID,
		LoginResponse: ke2.Serialize(),
	}, nil
}

func (s *authService) UnlockFinish(ctx context.Context, userID int64, unlockID string, finishLoginRequest []byte) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, externalResourceTimeout)
	defer cancel()

	// Consume the challenge even if the client's proof is invalid.
	value, err := s.cache.GetDel(ctx, unlockCacheKey(userID, unlockID))
	if err != nil {
		if cache.IsMiss(err) {
			return false, response.BadRequestError(auth.ErrSessionExpired.Error(), "unlock session expired")
		}
		return false, response.InternalServerError("failed to load unlock state")
	}

	ke3, err := s.opaqueServer.Deserialize.KE3(finishLoginRequest)
	if err != nil {
		return false, response.BadRequestError(auth.ErrInvalidCredential.Error(), "invalid credentials")
	}

	expectedMAC, err := base64.StdEncoding.DecodeString(value)
	if err != nil || len(expectedMAC) != len(ke3.ClientMac) {
		return false, response.InternalServerError("invalid unlock state")
	}

	if err := s.opaqueServer.LoginFinish(ke3, expectedMAC); err != nil {
		return false, response.BadRequestError(auth.ErrInvalidCredential.Error(), "invalid credentials")
	}

	return true, nil
}

func (s *authService) RegistrationStart(ctx context.Context, session string, registerRequest []byte) (response.RegistrationStartResponse, error) {
	session = strings.TrimSpace(session)
	if session == "" {
		return response.RegistrationStartResponse{}, response.BadRequestError(auth.ErrSessionRequired.Error(), "register session is required")
	}

	req, err := s.opaqueServer.Deserialize.RegistrationRequest(registerRequest)
	if err != nil || req.BlindedMessage.IsIdentity() {
		return response.RegistrationStartResponse{}, response.BadRequestError(auth.ErrValidation.Error(), "invalid OPAQUE registration request")
	}

	ctx, cancel := context.WithTimeout(ctx, externalResourceTimeout)
	defer cancel()

	userID, err := s.cache.GetOrSetForSession(
		ctx,
		s.tokenManager.RegisterSessionKey(session),
		s.tokenManager.RegisterUserIDKey(session),
		strconv.FormatInt(s.idGen.NewID(), 10),
	)
	if err != nil {
		if cache.IsMiss(err) {
			return response.RegistrationStartResponse{}, response.BadRequestError(auth.ErrSessionExpired.Error(), "register session is invalid or expired")
		}
		return response.RegistrationStartResponse{}, response.InternalServerError("failed to reserve registration user ID")
	}

	result, err := s.opaqueServer.RegistrationResponse(req, []byte(userID), nil)
	if err != nil {
		return response.RegistrationStartResponse{}, response.InternalServerError("failed to create OPAQUE registration response")
	}

	return response.RegistrationStartResponse{RegistrationResponse: result.Serialize()}, nil
}

func (s *authService) RequestOTP(ctx context.Context, email string) (response.RequestOTPResponse, error) {
	email = normalizeEmail(email)
	if email == "" {
		return response.RequestOTPResponse{}, response.BadRequestError(auth.ErrFieldEmailRequired.Error(), "email is required")
	}

	if exists, _ := s.authRepo.EmailExists(ctx, email); !exists {
		return response.RequestOTPResponse{
			ExpiresIn: otpExpiresInSeconds,
		}, nil
	}

	otp, err := generateOTP()
	if err != nil {
		return response.RequestOTPResponse{}, response.InternalServerError("failed to generate otp")
	}

	if err := s.cache.Set(ctx, otpCacheKey(email), otp, otpTTL); err != nil {
		return response.RequestOTPResponse{}, response.InternalServerError("failed to store otp")
	}

	if err := s.mail.SendOTP(email, otp); err != nil {
		_ = s.cache.Del(ctx, otpCacheKey(email))
		return response.RequestOTPResponse{}, err
	}

	return response.RequestOTPResponse{
		ExpiresIn: otpExpiresInSeconds,
	}, nil
}

func (s *authService) VerifyOTP(ctx context.Context, input VerifyOTPInput) (response.VerifyOTPResponse, error) {
	email := normalizeEmail(input.Email)
	otp := strings.TrimSpace(input.OTP)
	if email == "" {
		return response.VerifyOTPResponse{}, response.BadRequestError(auth.ErrFieldEmailRequired.Error(), "email is required")
	}
	if !isOTP(otp) {
		return response.VerifyOTPResponse{}, response.BadRequestError(auth.ErrInvalidOTP.Error(), "otp must be a 6 digit number")
	}

	storedOTP, err := s.cache.Get(ctx, otpCacheKey(email))
	if err != nil {
		if cache.IsMiss(err) {
			return response.VerifyOTPResponse{}, response.BadRequestError(auth.ErrInvalidOTP.Error(), "otp is invalid or expired")
		}
		return response.VerifyOTPResponse{}, response.InternalServerError("failed to validate otp")
	}
	if storedOTP != otp {
		return response.VerifyOTPResponse{}, response.BadRequestError(auth.ErrInvalidOTP.Error(), "otp is invalid or expired")
	}

	user, err := s.authRepo.GetByEmail(ctx, email)
	if err != nil {
		if errors.Is(err, auth.ErrUserNotFound) {
			return response.VerifyOTPResponse{}, response.BadRequestError(auth.ErrUserNotFound.Error(), "user not found")
		}
		return response.VerifyOTPResponse{}, response.InternalServerError(err.Error())
	}

	_ = s.cache.Del(ctx, otpCacheKey(email))

	accessToken, err := s.tokenManager.GenerateAccessToken(user.ID)
	if err != nil {
		return response.VerifyOTPResponse{}, response.InternalServerError(err.Error())
	}

	userSession, err := s.tokenManager.GenerateUserSession(input.IPAddress, input.UserAgent, input.Device)
	if err != nil {
		return response.VerifyOTPResponse{}, response.InternalServerError(err.Error())
	}

	if err := s.authRepo.CreateSession(ctx, user.ID, userSession); err != nil {
		return response.VerifyOTPResponse{}, response.BadRequestError(auth.ErrInvalidCredential.Error(), "invalid create session")
	}

	return response.VerifyOTPResponse{
		Email:      email,
		IsVerified: true,
		Token: response.TokenResponse{
			AccessToken:  accessToken,
			RefreshToken: userSession.RefreshToken,
		},
	}, nil
}

func (s *authService) Logout(ctx context.Context, userID int64, token string) {
	if userID < 0 {
		return
	}

	if token == "" {
		return
	}

	tokenHash := internal.HashString(token)
	if err := s.authRepo.RevokeSession(ctx, userID, tokenHash); err != nil {
		if errors.Is(err, auth.ErrTokenNotFound) {
			return
		}
	}
}

func (s *authService) RefreshToken(ctx context.Context, refreshToken string) (response.TokenResponse, error) {
	if s.jwtCfg == nil {
		return response.TokenResponse{}, response.InternalServerError("jwt config is required")
	}

	refreshToken = strings.TrimSpace(refreshToken)
	if refreshToken == "" {
		return response.TokenResponse{}, response.Unauthorized()
	}

	oldRefreshTokenHash := internal.HashString(refreshToken)
	session, err := s.authRepo.GetSessionByRefreshTokenHash(ctx, oldRefreshTokenHash)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return response.TokenResponse{}, response.Unauthorized()
		}
		return response.TokenResponse{}, response.InternalServerError("failed to get session")
	}

	if session.RevokeAt != nil {
		return response.TokenResponse{}, response.BadRequestError(auth.ErrTokenExpired.Error(), "refresh token expired")
	}

	now := time.Now().UTC()
	if !session.ExpiresAt.IsZero() && now.After(session.ExpiresAt) {
		fmt.Printf("Expired at %v", session.ExpiresAt)
		return response.TokenResponse{}, response.Unauthorized()
	}

	accessToken, err := s.tokenManager.GenerateAccessToken(session.UserID)
	if err != nil {
		return response.TokenResponse{}, response.InternalServerError(err.Error())
	}

	newRefreshToken, err := s.tokenManager.GenerateSecureToken(tokenByteSize)
	if err != nil {
		return response.TokenResponse{}, response.InternalServerError("failed to generate refresh token")
	}

	newRefreshTokenHash := internal.HashString(newRefreshToken)
	expiresAt := now.Add(s.jwtCfg.RefreshExp)

	if err := s.authRepo.UpdateRefreshToken(ctx, session.ID, oldRefreshTokenHash, newRefreshTokenHash, expiresAt, now); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return response.TokenResponse{}, response.Unauthorized()
		}
		return response.TokenResponse{}, response.InternalServerError("failed to update refresh token")
	}

	return response.TokenResponse{
		AccessToken:  accessToken,
		RefreshToken: newRefreshToken,
	}, nil
}

func (s *authService) GetRegisterSession(ctx context.Context, session string) (response.RegisterSessionResponse, error) {
	if session == "" {
		return response.RegisterSessionResponse{}, response.BadRequestError(auth.ErrSessionRequired.Error(), "session is required")
	}

	isSession, err := s.cache.Get(ctx, s.tokenManager.RegisterSessionKey(session))
	if err != nil || isSession == "" {
		return response.RegisterSessionResponse{}, response.BadRequestError(auth.ErrSessionRequired.Error(), "session not found")
	}

	email, err := s.cache.Get(ctx, s.tokenManager.RegisterSessionKey(session))
	if err != nil || email == "" {
		return response.RegisterSessionResponse{}, response.BadRequestError(auth.ErrSessionRequired.Error(), "session data not found")
	}

	return response.RegisterSessionResponse{
		Email: email,
	}, nil
}

func (s *authService) SendVerifyLink(ctx context.Context, input SendVerificationLinkInput) error {
	email := normalizeEmail(input.Email)
	if email == "" {
		return response.BadRequestError(auth.ErrFieldEmailRequired.Error(), "email is required")
	}

	exists, _ := s.authRepo.EmailExists(ctx, email)
	if exists {
		return response.NewAppErr(http.StatusConflict, auth.ErrEmailAlreadyExists.Error(), "email already registered")
	}

	token, err := s.tokenManager.GenerateSecureToken(tokenByteSize)
	if err != nil {
		return response.InternalServerError("failed to generate verification token")
	}

	if err := s.cache.Set(ctx, s.tokenManager.RegisterVerificationKey(token), email, verificationTokenTTL); err != nil {
		return response.InternalServerError("failed to store verification token")
	}

	link := s.verificationLink(token)
	if err := s.mail.SendVerifyLink(email, link); err != nil {
		return response.InternalServerError("failed to send verification link")
	}

	return nil
}

func (s *authService) VerifyEmail(ctx context.Context, token string) (string, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return "", response.BadRequestError(auth.ErrTokenExpired.Error(), "token is required")
	}

	email, err := s.cache.GetDel(ctx, s.tokenManager.RegisterVerificationKey(token))
	if err != nil {
		if cache.IsMiss(err) {
			return "", response.BadRequestError(auth.ErrTokenExpired.Error(), "verification token is invalid or expired")
		}
		return "", response.InternalServerError("failed to validate verification token")
	}

	session, err := s.tokenManager.GenerateSecureToken(tokenByteSize)
	if err != nil {
		return "", response.InternalServerError("failed to generate register session")
	}

	if err := s.cache.Set(ctx, s.tokenManager.RegisterSessionKey(session), email, registerSessionTTL); err != nil {
		return "", response.InternalServerError("failed to store register session")
	}

	return session, nil
}

func (s *authService) verificationLink(token string) string {
	baseURL := strings.TrimRight(s.appCfg.FrontendURL, "/")
	return fmt.Sprintf("%s/auth/verify-email?token=%s", baseURL, url.QueryEscape(token))
}

func normalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

func generateOTP() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1000000))
	if err != nil {
		return "", err
	}

	return fmt.Sprintf("%0*d", otpDigits, n.Int64()), nil
}

func unlockCacheKey(userID int64, unlockID string) string {
	return fmt.Sprintf("%s:%d:%s", unlockIDPrefix, userID, unlockID)
}

func otpCacheKey(email string) string {
	return fmt.Sprintf("auth_otp:%s", email)
}

func isOTP(value string) bool {
	if len(value) != otpDigits {
		return false
	}

	for _, r := range value {
		if r < '0' || r > '9' {
			return false
		}
	}

	return true
}
