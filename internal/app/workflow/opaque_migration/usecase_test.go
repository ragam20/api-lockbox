package opaquemigration

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"testing"
	"time"

	"lockbox/internal"
	"lockbox/internal/app/auth"
	"lockbox/internal/app/auth/domain"
	"lockbox/internal/cache"
	"lockbox/internal/http/response"

	"github.com/bytemare/opaque"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

func TestMigrationRequiresRecentSessionAtEveryStep(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		name   string
		change func(*migrationFixture)
	}{
		{"missing refresh token", func(f *migrationFixture) { f.start.RefreshToken = "" }},
		{"unknown refresh token", func(f *migrationFixture) { f.start.RefreshToken = "unknown" }},
		{"wrong user", func(f *migrationFixture) { f.start.UserID++ }},
		{"revoked", func(f *migrationFixture) { f.repo.session.RevokeAt = &now }},
		{"expired", func(f *migrationFixture) { f.repo.session.ExpiresAt = now.Add(-time.Minute) }},
		{"future session", func(f *migrationFixture) { f.repo.session.CreatedAt = now.Add(time.Minute) }},
		{"OTP expired", func(f *migrationFixture) { f.repo.session.CreatedAt = now.Add(-6 * time.Minute) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newMigrationFixture(t)
			tc.change(f)
			_, err := f.flow.Start(t.Context(), f.start)
			requireMigrationError(t, err, 403, auth.ErrReauthRequired.Error())
			_, err = f.flow.Challenge(t.Context(), ChallengeInput{Session: f.start.Session})
			requireMigrationError(t, err, 403, auth.ErrReauthRequired.Error())
			_, err = f.flow.Finish(t.Context(), FinishInput{Session: f.start.Session})
			requireMigrationError(t, err, 403, auth.ErrReauthRequired.Error())
			if len(f.store.attempts) != 0 || len(f.store.data) != 0 || f.tx.calls != 0 {
				t.Fatal("unauthorized migration must not count attempts, save state or start a transaction")
			}
		})
	}
}

func TestMigrationStartErrors(t *testing.T) {
	failure := errors.New("unavailable")
	for _, tc := range []struct {
		name   string
		change func(*migrationFixture)
		status int
		code   string
	}{
		{"session lookup", func(f *migrationFixture) { f.repo.sessionErr = failure }, 500, "INTERNAL_SERVER_ERROR"},
		{"already migrated", func(f *migrationFixture) { f.repo.legacyErr = auth.ErrMigrationConflict }, 409, auth.ErrMigrationConflict.Error()},
		{"credential lookup", func(f *migrationFixture) { f.repo.legacyErr = failure }, 500, "INTERNAL_SERVER_ERROR"},
		{"invalid credentials in storage", func(f *migrationFixture) { f.repo.legacy.AuthVerifierSalt = "" }, 500, "INTERNAL_SERVER_ERROR"},
		{"invalid request", func(f *migrationFixture) { f.start.RegisterRequest = nil }, 400, auth.ErrValidation.Error()},
		{"rate limiter unavailable", func(f *migrationFixture) { f.store.attemptErr = failure }, 500, "INTERNAL_SERVER_ERROR"},
		{"cache write", func(f *migrationFixture) { f.store.setErr = failure }, 500, "INTERNAL_SERVER_ERROR"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newMigrationFixture(t)
			tc.change(f)
			result, err := f.flow.Start(t.Context(), f.start)
			requireMigrationError(t, err, tc.status, tc.code)
			if result.MigrationID != "" || len(f.store.data) != 0 || f.tx.calls != 0 {
				t.Fatal("failed start must not grant a migration or update credentials")
			}
		})
	}
}

func TestMigrationRateLimitAppliesAcrossSessions(t *testing.T) {
	f := newMigrationFixture(t)
	wrong := f.start
	wrong.AuthVerifier = "wrong"
	for range 5 {
		_, err := f.flow.Start(t.Context(), wrong)
		requireMigrationError(t, err, 400, auth.ErrInvalidCredential.Error())
	}
	f.repo.session.ID++
	_, err := f.flow.Start(t.Context(), f.start)
	requireMigrationError(t, err, 429, auth.ErrTooManyAttempts.Error())
	if len(f.store.data) != 0 {
		t.Fatal("failed attempts must not create migration state")
	}

	f.start.UserID++
	f.repo.session.UserID = f.start.UserID
	_, err = f.flow.Start(t.Context(), f.start)
	check(t, err)
}

func TestMigrationChallengeConsumesGrantOnlyForItsSession(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*migrationFixture, *ChallengeInput)
		status int
		code   string
	}{
		{"invalid record", func(_ *migrationFixture, in *ChallengeInput) {
			in.RegistrationRecord = []byte("invalid")
		}, 400, auth.ErrValidation.Error()},
		{"invalid login request", func(_ *migrationFixture, in *ChallengeInput) {
			in.UnlockStartRequest = nil
		}, 400, auth.ErrValidation.Error()},
		{"corrupt grant", func(f *migrationFixture, _ *ChallengeInput) {
			for key := range f.store.data {
				f.store.data[key] = "invalid JSON"
			}
		}, 500, "INTERNAL_SERVER_ERROR"},
		{"cache write fails", func(f *migrationFixture, _ *ChallengeInput) {
			f.store.setErr = errors.New("cache unavailable")
		}, 500, "INTERNAL_SERVER_ERROR"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newMigrationFixture(t)
			f.repo.session.ExpiresAt = time.Now().Add(time.Minute)
			input := f.startMigration(t)
			if f.store.ttl <= 0 || f.store.ttl > time.Minute {
				t.Fatalf("grant must expire with the session, got TTL %v", f.store.ttl)
			}
			f.repo.session.ID++
			_, err := f.flow.Challenge(t.Context(), input)
			requireMigrationError(t, err, 400, auth.ErrSessionExpired.Error())
			f.repo.session.ID--

			tc.change(f, &input)
			_, err = f.flow.Challenge(t.Context(), input)
			requireMigrationError(t, err, tc.status, tc.code)
			_, err = f.flow.Challenge(t.Context(), input)
			requireMigrationError(t, err, 400, auth.ErrSessionExpired.Error())
			if f.tx.calls != 0 || len(f.store.data) != 0 {
				t.Fatal("failed challenge must not save state or change credentials")
			}
		})
	}
}

func TestMigrationFinish(t *testing.T) {
	for _, tc := range []struct {
		name    string
		change  func(*migrationFixture, *FinishInput)
		status  int
		code    string
		txCalls int
	}{
		{"success", nil, 0, "", 1},
		{"wrong proof", func(_ *migrationFixture, in *FinishInput) {
			in.FinishLoginRequest[0] ^= 1
		}, 400, auth.ErrInvalidCredential.Error(), 0},
		{"credentials changed since start", func(f *migrationFixture, _ *FinishInput) {
			updated := f.repo.legacy.UpdatedAt.Add(time.Second)
			f.repo.legacy.UpdatedAt = &updated
		}, 409, auth.ErrMigrationConflict.Error(), 1},
		{"missing cached record", func(f *migrationFixture, _ *FinishInput) {
			for key := range f.store.data {
				f.store.data[key] = "{}"
			}
		}, 500, "INTERNAL_SERVER_ERROR", 0},
		{"database write fails", func(f *migrationFixture, _ *FinishInput) {
			f.repo.writeErr = errors.New("update failed")
		}, 500, "INTERNAL_SERVER_ERROR", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newMigrationFixture(t)
			challenge := f.startMigration(t)
			pending, err := f.flow.Challenge(t.Context(), challenge)
			check(t, err)
			if pending.UnlockID == "" {
				t.Fatal("missing unlock ID")
			}
			if f.tx.calls != 0 || f.store.ttl != 90*time.Second {
				t.Fatalf("expected a 90s challenge without writes, got TTL %v and %d transactions", f.store.ttl, f.tx.calls)
			}
			ke2, err := f.client.Deserialize.KE2(pending.LoginResponse)
			check(t, err)
			ke3, _, _, err := f.client.GenerateKE3(ke2, nil, []byte("lockbox"))
			check(t, err)
			input := FinishInput{Session: f.start.Session, UnlockID: pending.UnlockID, FinishLoginRequest: ke3.Serialize()}
			if tc.change != nil {
				tc.change(f, &input)
			}
			ok, err := f.flow.Finish(t.Context(), input)
			if tc.status == 0 {
				check(t, err)
				if !ok || !bytes.Equal(f.repo.record, challenge.RegistrationRecord) {
					t.Fatal("expected only the proven registration record to be stored")
				}
			} else {
				requireMigrationError(t, err, tc.status, tc.code)
				if ok || f.repo.record != nil {
					t.Fatal("failed migration must not replace credentials")
				}
			}
			_, err = f.flow.Finish(t.Context(), input)
			requireMigrationError(t, err, 400, auth.ErrSessionExpired.Error())
			if f.tx.calls != tc.txCalls || (tc.txCalls > 0 && f.repo.db != &f.tx.db) {
				t.Fatalf("expected %d transactions using the bound repository, got %d", tc.txCalls, f.tx.calls)
			}
		})
	}
}

type migrationFixture struct {
	flow   Migration
	start  StartInput
	client *opaque.Client
	tx     migrationTx
	repo   migrationRepo
	store  migrationCache
}

func newMigrationFixture(t *testing.T) *migrationFixture {
	t.Helper()
	conf := opaque.DefaultConfiguration()
	server, err := conf.Server()
	check(t, err)
	sk, pk := conf.KeyGen()
	check(t, server.SetKeyMaterial(&opaque.ServerKeyMaterial{
		Identity: []byte("lockbox"), PrivateKey: sk, PublicKeyBytes: pk.Encode(), OPRFGlobalSeed: conf.GenerateOPRFSeed(),
	}))
	client, err := conf.Client()
	check(t, err)
	t.Cleanup(client.ClearState)
	request, err := client.RegistrationInit([]byte("test password"))
	check(t, err)
	session := Session{UserID: 42, RefreshToken: "refresh"}
	verifier := base64.StdEncoding.EncodeToString(opaque.RandomBytes(32))
	now := time.Now()
	f := &migrationFixture{
		client: client,
		start:  StartInput{Session: session, AuthVerifier: verifier, RegisterRequest: request.Serialize()},
		repo: migrationRepo{
			session: domain.UserSession{
				ID: 7, UserID: session.UserID, RefreshTokenHash: internal.HashString(session.RefreshToken),
				CreatedAt: now, ExpiresAt: now.Add(time.Hour),
			},
			legacy: domain.LegacyCredentials{AuthVerifier: verifier, AuthVerifierSalt: "c2FsdA==", UpdatedAt: &now},
		},
		store: migrationCache{data: make(map[string]string), attempts: make(map[string]int)},
	}
	f.flow = NewMigration(&f.tx, &f.repo, &f.store, auth.NewTokenManager(nil, nil), server)
	return f
}

func (f *migrationFixture) startMigration(t *testing.T) ChallengeInput {
	t.Helper()
	grant, err := f.flow.Start(t.Context(), f.start)
	check(t, err)
	if grant.MigrationID == "" {
		t.Fatal("missing migration ID")
	}
	reply, err := f.client.Deserialize.RegistrationResponse(grant.RegistrationResponse)
	check(t, err)
	record, _, err := f.client.RegistrationFinalize(reply, nil, []byte("lockbox"))
	check(t, err)
	f.client.ClearState()

	ke1, err := f.client.GenerateKE1([]byte("test password"))
	check(t, err)
	return ChallengeInput{
		Session: f.start.Session, MigrationID: grant.MigrationID,
		RegistrationRecord: record.Serialize(), UnlockStartRequest: ke1.Serialize(),
	}
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func requireMigrationError(t *testing.T, err error, status int, code string) {
	t.Helper()
	appErr, ok := errors.AsType[*response.AppErrResponse](err)
	if !ok || appErr.Status != status || appErr.Code != code {
		t.Fatalf("expected %d %s, got %#v", status, code, err)
	}
}

type migrationTx struct {
	db    gorm.DB
	calls int
}

func (tx *migrationTx) WithinTransaction(_ context.Context, fn func(*gorm.DB) error) error {
	tx.calls++
	return fn(&tx.db)
}

type migrationRepo struct {
	domain.AuthRepository
	session    domain.UserSession
	legacy     domain.LegacyCredentials
	sessionErr error
	legacyErr  error
	writeErr   error
	db         *gorm.DB
	record     []byte
}

func (r *migrationRepo) GetSessionByRefreshTokenHash(_ context.Context, hash string) (domain.UserSession, error) {
	if hash != r.session.RefreshTokenHash {
		return domain.UserSession{}, gorm.ErrRecordNotFound
	}
	return r.session, r.sessionErr
}

func (r *migrationRepo) GetLegacyCredentials(_ context.Context, userID int64) (domain.LegacyCredentials, error) {
	if userID != r.session.UserID {
		return domain.LegacyCredentials{}, gorm.ErrRecordNotFound
	}
	return r.legacy, r.legacyErr
}

func (r *migrationRepo) WithTx(db *gorm.DB) domain.AuthRepository {
	r.db = db
	return r
}

func (r *migrationRepo) MigrateCredentials(_ context.Context, userID int64, version *time.Time, record []byte) error {
	if userID != r.session.UserID || version == nil || !version.Equal(*r.legacy.UpdatedAt) {
		return auth.ErrMigrationConflict
	}
	if r.writeErr != nil {
		return r.writeErr
	}
	r.record = record
	return nil
}

type migrationCache struct {
	cache.Store
	data       map[string]string
	attempts   map[string]int
	ttl        time.Duration
	attemptErr error
	setErr     error
}

func (c *migrationCache) AllowAttempt(_ context.Context, key string, limit int, _ time.Duration) (bool, error) {
	c.attempts[key]++
	return c.attempts[key] <= limit, c.attemptErr
}

func (c *migrationCache) Set(_ context.Context, key, value string, ttl time.Duration) error {
	if c.setErr != nil {
		return c.setErr
	}
	c.data[key] = value
	c.ttl = ttl
	return nil
}

func (c *migrationCache) GetDel(_ context.Context, key string) (string, error) {
	value, ok := c.data[key]
	if !ok {
		return "", redis.Nil
	}
	delete(c.data, key)
	return value, nil
}
