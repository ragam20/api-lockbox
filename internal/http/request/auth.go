package request

type RegistrationStartRequest struct {
	Session         string `json:"session" binding:"required"`
	RegisterRequest []byte `json:"registerRequest" binding:"required"`
}

type UnlockStartRequest struct {
	UnlockStartRequest []byte `json:"unlockStartRequest" binding:"required"`
}

type UnlockFinishRequest struct {
	UnlockID           string `json:"unlockId" binding:"required"`
	FinishLoginRequest []byte `json:"finishLoginRequest" binding:"required"`
}

type MigrationStartRequest struct {
	AuthVerifier    string `json:"authVerifier" binding:"required"`
	RegisterRequest []byte `json:"registerRequest" binding:"required"`
}

type MigrationChallengeRequest struct {
	MigrationID        string `json:"migrationId" binding:"required"`
	RegistrationRecord []byte `json:"registrationRecord" binding:"required"`
	UnlockStartRequest []byte `json:"unlockStartRequest" binding:"required"`
}

type SendVerifyLinkRequest struct {
	Email string `json:"email" binding:"required,email"`
}

type RequestOTPRequest struct {
	Email string `json:"email" binding:"required,email"`
}

type VerifyOTPRequest struct {
	Email string `json:"email" binding:"required,email"`
	OTP   string `json:"otp" binding:"required,len=6,numeric"`
}

type RegisterSessionRequest struct {
	Session string `json:"session" binding:"required"`
}

type RegisterRequest struct {
	Session            string `json:"session" binding:"required"`
	Name               string `json:"name" binding:"required"`
	RegistrationRecord []byte `json:"registrationRecord" binding:"required"`
	MasterKeySalt      string `json:"masterKeySalt" binding:"required"`
	VaultKeySalt       string `json:"vaultKeySalt" binding:"required"`
}
