package opaquemigration

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"lockbox/internal"
	"lockbox/internal/app/auth"
	"lockbox/internal/app/auth/domain"
	"lockbox/internal/cache"
	dbtx "lockbox/internal/database/transaction"
	"lockbox/internal/http/response"

	"github.com/bytemare/opaque"
	"gorm.io/gorm"
)

const (
	timeout       = 5 * time.Second
	otpWindow     = 5 * time.Minute
	challengeTTL  = 90 * time.Second
	maxAttempts   = 5
	tokenByteSize = 32

	grantPrefix     = "opaque_migration"
	challengePrefix = "opaque_migration_unlock"
)

type Migration interface {
	Start(context.Context, StartInput) (response.MigrationStartResponse, error)
	Challenge(context.Context, ChallengeInput) (response.UnlockStartResponse, error)
	Finish(context.Context, FinishInput) (bool, error)
}

type migration struct {
	tx     dbtx.TransactionManager
	repo   domain.AuthRepository
	cache  cache.Store
	tokens auth.TokenManager
	server *opaque.Server
}

func NewMigration(tx dbtx.TransactionManager, repo domain.AuthRepository, store cache.Store, tokens auth.TokenManager, server *opaque.Server) Migration {
	return &migration{tx: tx, repo: repo, cache: store, tokens: tokens, server: server}
}

type state struct {
	UpdatedAt *time.Time `json:"updatedAt"`
	Record    []byte     `json:"record,omitempty"`
	ClientMAC []byte     `json:"clientMAC,omitempty"`
}

func (s *migration) Start(ctx context.Context, input StartInput) (response.MigrationStartResponse, error) {
	var result response.MigrationStartResponse
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	session, err := s.authorize(ctx, input.Session)
	if err != nil {
		return result, err
	}
	credentials, err := s.repo.GetLegacyCredentials(ctx, input.UserID)
	if errors.Is(err, auth.ErrMigrationConflict) {
		return result, conflict()
	}
	if err != nil || !credentials.Valid() {
		return result, response.InternalServerError("failed to load legacy credentials")
	}

	req, err := s.server.Deserialize.RegistrationRequest(input.RegisterRequest)
	if err != nil || req.BlindedMessage.IsIdentity() {
		return result, response.BadRequestError(auth.ErrValidation.Error(), "invalid registration request")
	}
	allowed, err := s.cache.AllowAttempt(ctx, fmt.Sprintf("opaque_migration_attempts:%d", input.UserID), maxAttempts, otpWindow)
	if err != nil {
		return result, response.InternalServerError("failed to check migration limit")
	}
	if !allowed {
		return result, response.NewAppErr(http.StatusTooManyRequests, auth.ErrTooManyAttempts.Error(), "too many migration attempts")
	}
	if subtle.ConstantTimeCompare([]byte(input.AuthVerifier), []byte(credentials.AuthVerifier)) != 1 {
		return result, response.BadRequestError(auth.ErrInvalidCredential.Error(), "invalid credentials")
	}

	registration, err := s.server.RegistrationResponse(req, []byte(strconv.FormatInt(input.UserID, 10)), nil)
	if err != nil {
		return result, response.InternalServerError("failed to create OPAQUE registration response")
	}
	id, err := s.save(ctx, session, grantPrefix, state{UpdatedAt: credentials.UpdatedAt}, otpWindow)
	if err != nil {
		return result, err
	}
	return response.MigrationStartResponse{MigrationID: id, RegistrationResponse: registration.Serialize()}, nil
}

func (s *migration) Challenge(ctx context.Context, input ChallengeInput) (response.UnlockStartResponse, error) {
	var result response.UnlockStartResponse
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	session, err := s.authorize(ctx, input.Session)
	if err != nil {
		return result, err
	}
	pending, err := s.consume(ctx, session, grantPrefix, input.MigrationID)
	if err != nil {
		return result, err
	}

	record, err := auth.ParseRegistrationRecord(s.server.Deserialize, input.RegistrationRecord)
	if err != nil {
		return result, response.BadRequestError(auth.ErrValidation.Error(), "invalid registration record")
	}
	ke1, err := s.server.Deserialize.KE1(input.UnlockStartRequest)
	if err != nil {
		return result, response.BadRequestError(auth.ErrValidation.Error(), "invalid OPAQUE login request")
	}
	ke2, mac, err := auth.LoginChallenge(s.server, input.UserID, ke1, record)
	if err != nil {
		return result, err
	}
	pending.Record = input.RegistrationRecord
	pending.ClientMAC = mac
	id, err := s.save(ctx, session, challengePrefix, pending, challengeTTL)
	if err != nil {
		return result, err
	}
	return response.UnlockStartResponse{UnlockID: id, LoginResponse: ke2}, nil
}

func (s *migration) Finish(ctx context.Context, input FinishInput) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	session, err := s.authorize(ctx, input.Session)
	if err != nil {
		return false, err
	}
	pending, err := s.consume(ctx, session, challengePrefix, input.UnlockID)
	if err != nil {
		return false, err
	}
	if _, err := auth.ParseRegistrationRecord(s.server.Deserialize, pending.Record); err != nil {
		return false, response.InternalServerError("invalid migration state")
	}
	if err := auth.VerifyLogin(s.server, input.FinishLoginRequest, pending.ClientMAC); err != nil {
		return false, err
	}

	// Only the record used for KE2 may replace the credentials approved at Start.
	ctx, cancelCommit := context.WithDeadline(ctx, session.deadline)
	defer cancelCommit()
	err = s.tx.WithinTransaction(ctx, func(tx *gorm.DB) error {
		return s.repo.WithTx(tx).MigrateCredentials(ctx, input.UserID, pending.UpdatedAt, pending.Record)
	})
	if errors.Is(err, auth.ErrMigrationConflict) {
		return false, conflict()
	}
	if err != nil {
		return false, response.InternalServerError("failed to commit migration")
	}
	return true, nil
}

type authorization struct {
	userID    int64
	sessionID int64
	deadline  time.Time
}

func (s *migration) authorize(ctx context.Context, input Session) (authorization, error) {
	if input.RefreshToken == "" {
		return authorization{}, reauthRequired()
	}
	session, err := s.repo.GetSessionByRefreshTokenHash(ctx, internal.HashString(input.RefreshToken))
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return authorization{}, reauthRequired()
	}
	if err != nil {
		return authorization{}, response.InternalServerError("failed to load migration session")
	}

	// Refresh rotates the token, but never resets the original OTP window.
	now := time.Now()
	deadline := session.CreatedAt.Add(otpWindow)
	if session.ExpiresAt.Before(deadline) {
		deadline = session.ExpiresAt
	}
	if session.UserID != input.UserID || session.RevokeAt != nil || session.CreatedAt.After(now) || !now.Before(deadline) {
		return authorization{}, reauthRequired()
	}
	return authorization{userID: session.UserID, sessionID: session.ID, deadline: deadline}, nil
}

func (a authorization) key(prefix, id string) string {
	return fmt.Sprintf("%s:%d:%d:%s", prefix, a.userID, a.sessionID, id)
}

func (s *migration) save(ctx context.Context, session authorization, prefix string, pending state, ttl time.Duration) (string, error) {
	id, err := s.tokens.GenerateSecureToken(tokenByteSize)
	if err != nil {
		return "", response.InternalServerError("failed to generate migration token")
	}
	data, err := json.Marshal(pending)
	if err != nil {
		return "", response.InternalServerError("failed to encode migration state")
	}
	ttl = min(ttl, time.Until(session.deadline))
	if ttl < time.Millisecond {
		return "", reauthRequired()
	}
	if err := s.cache.Set(ctx, session.key(prefix, id), string(data), ttl); err != nil {
		return "", response.InternalServerError("failed to save migration state")
	}
	return id, nil
}

func (s *migration) consume(ctx context.Context, session authorization, prefix, id string) (state, error) {
	value, err := s.cache.GetDel(ctx, session.key(prefix, id))
	if cache.IsMiss(err) {
		return state{}, response.BadRequestError(auth.ErrSessionExpired.Error(), "migration step expired")
	}
	var pending state
	if err != nil || json.Unmarshal([]byte(value), &pending) != nil {
		return state{}, response.InternalServerError("failed to read migration state")
	}
	return pending, nil
}

func reauthRequired() error {
	return response.NewAppErr(http.StatusForbidden, auth.ErrReauthRequired.Error(), "recent OTP verification required")
}

func conflict() error {
	return response.NewAppErr(http.StatusConflict, auth.ErrMigrationConflict.Error(), "account changed or already migrated")
}
