package application

type SendVerificationLinkInput struct {
	Email string
}

type VerifyOTPInput struct {
	Email     string
	OTP       string
	UserAgent string
	IPAddress string
	Device    string
}

type VaultInput struct {
	VaultKeySalt string
}

type RegisterInput struct {
	Session            string
	Name               string
	RegistrationRecord []byte
	MasterKeySalt      string
	VaultKeySalt       string
}
