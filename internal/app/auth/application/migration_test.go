package application

import (
	"bytes"
	"context"
	"encoding/base64"
	"testing"
	"time"

	"lockbox/internal"
	"lockbox/internal/app/auth"
	"lockbox/internal/app/auth/domain"
	opaquemigration "lockbox/internal/app/workflow/opaque_migration"

	"github.com/bytemare/opaque"
	"gorm.io/gorm"
)

type testTransaction struct{}

func (testTransaction) WithinTransaction(_ context.Context, fn func(*gorm.DB) error) error {
	return fn(nil)
}

// Exercise the migration and normal unlock paths with the same account and server.
func TestMigrationThenUnlock(t *testing.T) {
	ctx := t.Context()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	expect := func(err, want error) {
		t.Helper()
		if got := mustAppErr(t, err).Code; got != want.Error() {
			t.Fatalf("got %s, want %s", got, want)
		}
	}
	conf := opaque.DefaultConfiguration()
	server, err := conf.Server()
	check(err)
	sk, pk := conf.KeyGen()
	identity := []byte("lockbox")
	check(server.SetKeyMaterial(&opaque.ServerKeyMaterial{
		Identity: identity, PrivateKey: sk, PublicKeyBytes: pk.Encode(), OPRFGlobalSeed: conf.GenerateOPRFSeed(),
	}))
	client, err := conf.Client()
	check(err)
	defer client.ClearState()

	const password = "test master password"
	session := opaquemigration.Session{UserID: 1234567890123456789, RefreshToken: "refresh"}
	verifier := base64.StdEncoding.EncodeToString(opaque.RandomBytes(32))
	salt := base64.StdEncoding.EncodeToString(opaque.RandomBytes(16))
	repo := &mockAuthRepo{
		user: domain.User{ID: session.UserID, AuthVerifier: &verifier, AuthVerifierSalt: &salt, UpdatedAt: time.Now()},
		session: domain.UserSession{
			ID: 1, UserID: session.UserID, RefreshTokenHash: internal.HashString(session.RefreshToken),
			CreatedAt: time.Now().Add(-6 * time.Minute), ExpiresAt: time.Now().Add(time.Hour),
		},
	}
	store := newMockCache()
	tokens := auth.NewTokenManager(nil, nil)
	flow := opaquemigration.NewMigration(testTransaction{}, repo, store, tokens, server)
	method, err := auth.CredentialMethod(server.Deserialize, repo.user)
	check(err)
	if method != "legacy" {
		t.Fatal("expected legacy profile before migration")
	}
	corrupt := repo.user
	corrupt.RegistrationRecord = []byte("invalid")
	if _, err := auth.CredentialMethod(server.Deserialize, corrupt); err == nil {
		t.Fatal("invalid OPAQUE record must not fall back to the legacy verifier")
	}

	reg, err := client.RegistrationInit([]byte(password))
	check(err)
	start := opaquemigration.StartInput{Session: session, AuthVerifier: verifier, RegisterRequest: reg.Serialize()}
	_, err = flow.Start(ctx, start)
	expect(err, auth.ErrReauthRequired)
	repo.session.CreatedAt = time.Now()
	wrong := start
	wrong.AuthVerifier = "invalid"
	_, err = flow.Start(ctx, wrong)
	expect(err, auth.ErrInvalidCredential)

	approved, err := flow.Start(ctx, start)
	check(err)
	reply, err := client.Deserialize.RegistrationResponse(approved.RegistrationResponse)
	check(err)
	record, _, err := client.RegistrationFinalize(reply, nil, identity)
	check(err)
	client.ClearState()
	ke1, err := client.GenerateKE1([]byte(password))
	check(err)
	challenge := opaquemigration.ChallengeInput{
		Session: session, MigrationID: approved.MigrationID, RegistrationRecord: record.Serialize(), UnlockStartRequest: ke1.Serialize(),
	}
	repo.session.ID = 2
	_, err = flow.Challenge(ctx, challenge)
	expect(err, auth.ErrSessionExpired)
	repo.session.ID = 1
	pending, err := flow.Challenge(ctx, challenge)
	check(err)
	_, err = flow.Challenge(ctx, challenge)
	expect(err, auth.ErrSessionExpired)
	if repo.user.RegistrationRecord != nil || repo.user.AuthVerifier == nil {
		t.Fatal("credentials changed before KE3")
	}

	ke2, err := client.Deserialize.KE2(pending.LoginResponse)
	check(err)
	ke3, _, _, err := client.GenerateKE3(ke2, nil, identity)
	check(err)
	// A separate attempt with a wrong proof must leave the account untouched.
	second, err := flow.Start(ctx, start)
	check(err)
	challenge.MigrationID = second.MigrationID
	other, err := flow.Challenge(ctx, challenge)
	check(err)
	wrongProof := opaquemigration.FinishInput{Session: session, UnlockID: other.UnlockID, FinishLoginRequest: ke3.Serialize()}
	_, err = flow.Finish(ctx, wrongProof)
	expect(err, auth.ErrInvalidCredential)
	_, err = flow.Finish(ctx, wrongProof)
	expect(err, auth.ErrSessionExpired)
	if repo.withTxCalls != 0 || repo.user.AuthVerifier == nil {
		t.Fatal("invalid proof must not start a credential update")
	}

	finish := opaquemigration.FinishInput{Session: session, UnlockID: pending.UnlockID, FinishLoginRequest: ke3.Serialize()}
	ok, err := flow.Finish(ctx, finish)
	check(err)
	if !ok || repo.user.AuthVerifier != nil || repo.user.AuthVerifierSalt != nil || !bytes.Equal(repo.user.RegistrationRecord, record.Serialize()) {
		t.Fatal("expected only the proven OPAQUE record to remain")
	}
	method, err = auth.CredentialMethod(server.Deserialize, repo.user)
	check(err)
	if method != "opaque" {
		t.Fatal("expected OPAQUE profile after migration")
	}
	_, err = flow.Finish(ctx, finish)
	expect(err, auth.ErrSessionExpired)
	_, err = flow.Start(ctx, start)
	expect(err, auth.ErrMigrationConflict)

	client.ClearState()
	service := &authService{authRepo: repo, cache: store, tokenManager: tokens, opaqueServer: server}
	ke1, err = client.GenerateKE1([]byte(password))
	check(err)
	login, err := service.UnlockStart(ctx, session.UserID, ke1.Serialize())
	check(err)
	ke2, err = client.Deserialize.KE2(login.LoginResponse)
	check(err)
	ke3, _, _, err = client.GenerateKE3(ke2, nil, identity)
	check(err)
	ok, err = service.UnlockFinish(ctx, session.UserID, login.UnlockID, ke3.Serialize())
	check(err)
	if !ok {
		t.Fatal("normal unlock failed after migration")
	}
}
