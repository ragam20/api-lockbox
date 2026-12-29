package registration

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"

	"lockbox/internal/app/auth"
	authapp "lockbox/internal/app/auth/application"
	authdomain "lockbox/internal/app/auth/domain"
	vaultdomain "lockbox/internal/app/vault/domain"
	"lockbox/internal/cache"
	"lockbox/internal/http/response"
	"lockbox/internal/idgen"

	"github.com/bytemare/opaque"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

const email = "user@example.com"

func TestRegistrationRejectsInvalidInputAndSession(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*registrationFixture)
		status int
		code   string
	}{
		{"blank session", func(f *registrationFixture) { f.input.Session = " " }, 400, auth.ErrSessionRequired.Error()},
		{"blank name", func(f *registrationFixture) { f.input.Name = " " }, 400, auth.ErrFieldNameRequired.Error()},
		{"invalid master salt", func(f *registrationFixture) { f.input.MasterKeySalt = "!" }, 400, auth.ErrValidation.Error()},
		{"invalid vault salt", func(f *registrationFixture) { f.input.VaultKeySalt = "!" }, 400, auth.ErrValidation.Error()},
		{"empty salt", func(f *registrationFixture) { f.input.VaultKeySalt = " " }, 400, auth.ErrValidation.Error()},
		{"invalid record", func(f *registrationFixture) { f.input.RegistrationRecord = nil }, 400, auth.ErrValidation.Error()},
		{"missing email", func(f *registrationFixture) { delete(f.store.data, f.sessionKey) }, 400, auth.ErrSessionExpired.Error()},
		{"missing ID", func(f *registrationFixture) { delete(f.store.data, f.userIDKey) }, 400, auth.ErrSessionExpired.Error()},
		{"empty email", func(f *registrationFixture) { f.store.data[f.sessionKey] = " " }, 500, "INTERNAL_SERVER_ERROR"},
		{"non-canonical ID", func(f *registrationFixture) { f.store.data[f.userIDKey] = "042" }, 500, "INTERNAL_SERVER_ERROR"},
		{"zero ID", func(f *registrationFixture) { f.store.data[f.userIDKey] = "0" }, 500, "INTERNAL_SERVER_ERROR"},
		{"cache failure", func(f *registrationFixture) { f.store.err = errors.New("redis unavailable") }, 500, "INTERNAL_SERVER_ERROR"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRegistrationFixture(t)
			tc.change(f)
			user, err := f.flow.Execute(t.Context(), f.input)
			requireRegistrationError(t, user, err, tc.status, tc.code)
			if len(f.tx.calls) != 0 {
				t.Fatalf("unexpected database calls: %v", f.tx.calls)
			}
		})
	}
}

func TestRegistrationExecute(t *testing.T) {
	failure := errors.New("database unavailable")
	for _, tc := range []struct {
		name   string
		failAt string
		err    error
		calls  []string
		status int
		code   string
	}{
		{"success", "", nil, []string{"email", "user", "argon", "vault", "commit"}, 0, ""},
		{"email already registered", "email", nil, []string{"email"}, 409, auth.ErrEmailAlreadyExists.Error()},
		{"email lookup fails", "email", failure, []string{"email"}, 500, "INTERNAL_SERVER_ERROR"},
		{"concurrent registration", "user", gorm.ErrDuplicatedKey, []string{"email", "user"}, 409, auth.ErrEmailAlreadyExists.Error()},
		{"create user fails", "user", failure, []string{"email", "user"}, 500, auth.ErrFailedRegister.Error()},
		{"create argon fails", "argon", failure, []string{"email", "user", "argon"}, 500, auth.ErrFailedRegister.Error()},
		{"create vault fails", "vault", failure, []string{"email", "user", "argon", "vault"}, 500, auth.ErrFailedRegister.Error()},
		{"commit fails", "commit", failure, []string{"email", "user", "argon", "vault", "commit"}, 500, auth.ErrFailedRegister.Error()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRegistrationFixture(t)
			tx := &f.tx
			tx.failAt, tx.err = tc.failAt, tc.err
			user, err := f.flow.Execute(t.Context(), f.input)
			if !slices.Equal(tx.calls, tc.calls) {
				t.Fatalf("calls = %v, want %v", tx.calls, tc.calls)
			}
			if tc.status != 0 {
				requireRegistrationError(t, user, err, tc.status, tc.code)
				if f.store.data[f.sessionKey] != email || f.store.data[f.userIDKey] != "42" {
					t.Fatal("failed registration must preserve both session keys")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			want := authdomain.User{
				ID: 42, Name: "Alice", Email: email, EmailVerified: true,
				MasterKeySalt: f.input.MasterKeySalt, RegistrationRecord: f.input.RegistrationRecord,
			}
			if !reflect.DeepEqual(user, &want) || !reflect.DeepEqual(tx.user, want) {
				t.Fatal("expected the saved and returned user to match the verified registration")
			}
			if tx.argon != vaultdomain.NewDefaultArgonConfig(1) || tx.vault != vaultdomain.NewDefaultVault(2, f.input.VaultKeySalt) {
				t.Fatalf("unexpected defaults: %+v, %+v", tx.argon, tx.vault)
			}
			if len(f.store.data) != 0 {
				t.Fatalf("expected both session keys to be removed, got %v", f.store.data)
			}
		})
	}
}

type registrationFixture struct {
	flow       Registration
	input      authapp.RegisterInput
	store      sessionCache
	tx         registrationTx
	sessionKey string
	userIDKey  string
}

func newRegistrationFixture(t *testing.T) *registrationFixture {
	t.Helper()
	conf := opaque.DefaultConfiguration()
	server, err := conf.Server()
	if err != nil {
		t.Fatal(err)
	}
	record, err := conf.GetFakeRecord([]byte("42"))
	if err != nil {
		t.Fatal(err)
	}
	tokens := auth.NewTokenManager(nil, nil)
	f := &registrationFixture{
		input: authapp.RegisterInput{
			Session: " session ", Name: " Alice ", RegistrationRecord: record.Serialize(),
			MasterKeySalt: "bWFzdGVy", VaultKeySalt: "dmF1bHQ=",
		},
		tx:         registrationTx{t: t},
		sessionKey: tokens.RegisterSessionKey("session"),
		userIDKey:  tokens.RegisterUserIDKey("session"),
	}
	f.store.data = map[string]string{f.sessionKey: email, f.userIDKey: "42"}
	f.flow = NewRegistration(&f.tx, authRepo{tx: &f.tx}, vaultRepo{tx: &f.tx}, &f.store, &stubIDGen{}, tokens, server)
	return f
}

func requireRegistrationError(t *testing.T, user *authdomain.User, err error, status int, code string) {
	t.Helper()
	appErr, ok := errors.AsType[*response.AppErrResponse](err)
	if user != nil || !ok || appErr.Status != status || appErr.Code != code {
		t.Fatalf("expected nil user and %d %s, got user=%v err=%#v", status, code, user, err)
	}
}

type sessionCache struct {
	cache.Store
	data map[string]string
	err  error
}

func (c *sessionCache) Get(_ context.Context, key string) (string, error) {
	value, ok := c.data[key]
	if !ok {
		return "", redis.Nil
	}
	return value, c.err
}

func (c *sessionCache) Del(_ context.Context, keys ...string) error {
	for _, key := range keys {
		delete(c.data, key)
	}
	return nil
}

type stubIDGen struct {
	idgen.IDGenerator
	id int64
}

func (g *stubIDGen) NewID() int64 {
	g.id++
	return g.id
}

type registrationTx struct {
	t      *testing.T
	db     gorm.DB
	failAt string
	err    error
	calls  []string
	user   authdomain.User
	argon  vaultdomain.ArgonConfig
	vault  vaultdomain.Vault
}

func (tx *registrationTx) step(name string) error {
	tx.calls = append(tx.calls, name)
	if tx.failAt == name {
		return tx.err
	}
	return nil
}

func (tx *registrationTx) WithinTransaction(_ context.Context, fn func(*gorm.DB) error) error {
	if err := fn(&tx.db); err != nil {
		return err
	}
	return tx.step("commit")
}

type authRepo struct {
	authdomain.AuthRepository
	tx *registrationTx
	db *gorm.DB
}

func (r authRepo) WithTx(db *gorm.DB) authdomain.AuthRepository {
	r.db = db
	return r
}

func (r authRepo) EmailExists(_ context.Context, address string) (bool, error) {
	if address != email {
		r.tx.t.Fatalf("email lookup = %q, want %q", address, email)
	}
	return r.tx.failAt == "email" && r.tx.err == nil, r.tx.step("email")
}

func (r authRepo) CreateUser(_ context.Context, user authdomain.User) error {
	if r.db != &r.tx.db {
		r.tx.t.Fatal("user created outside the transaction")
	}
	r.tx.user = user
	return r.tx.step("user")
}

type vaultRepo struct {
	vaultdomain.VaultRepository
	tx *registrationTx
	db *gorm.DB
}

func (r vaultRepo) WithTx(db *gorm.DB) vaultdomain.VaultRepository {
	r.db = db
	return r
}

func (r vaultRepo) CreateArgonConfig(_ context.Context, config vaultdomain.ArgonConfig, userID int64) error {
	if r.db != &r.tx.db || userID != 42 {
		r.tx.t.Fatal("expected argon config for the reserved user in the registration transaction")
	}
	r.tx.argon = config
	return r.tx.step("argon")
}

func (r vaultRepo) CreateVault(_ context.Context, data vaultdomain.Vault, userID int64) error {
	if r.db != &r.tx.db || userID != 42 {
		r.tx.t.Fatal("expected vault for the reserved user in the registration transaction")
	}
	r.tx.vault = data
	return r.tx.step("vault")
}
