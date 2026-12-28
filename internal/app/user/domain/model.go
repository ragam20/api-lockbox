package domain

import "time"

type User struct {
	ID               int64
	Name             string
	Email            string
	PublicImgID      *string
	ImgURL           *string
	AuthMethod       string
	AuthVerifierSalt string
	MasterKeySalt    string
	EmailVerified    bool
	CreatedAt        time.Time
	UpdatedAt        time.Time
}
