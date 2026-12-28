package opaquemigration

// Session comes from the JWT middleware and refresh cookie, never the JSON body.
type Session struct {
	UserID       int64
	RefreshToken string
}

type StartInput struct {
	Session
	AuthVerifier    string
	RegisterRequest []byte
}

type ChallengeInput struct {
	Session
	MigrationID        string
	RegistrationRecord []byte
	UnlockStartRequest []byte
}

type FinishInput struct {
	Session
	UnlockID           string
	FinishLoginRequest []byte
}
