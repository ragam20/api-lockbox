package auth

import (
	"errors"
	"strconv"

	"lockbox/internal/app/auth/domain"
	"lockbox/internal/http/response"

	"github.com/bytemare/opaque"
	"github.com/bytemare/opaque/message"
)

func CredentialMethod(decoder *opaque.Deserializer, user domain.User) (string, error) {
	// A malformed OPAQUE record must never cause a downgrade to legacy.
	if user.RegistrationRecord != nil {
		if _, err := ParseRegistrationRecord(decoder, user.RegistrationRecord); err != nil {
			return "", errors.New("invalid OPAQUE registration record")
		}
		return "opaque", nil
	}
	if user.AuthVerifier == nil || user.AuthVerifierSalt == nil {
		return "", errors.New("missing credentials")
	}
	legacy := domain.LegacyCredentials{AuthVerifier: *user.AuthVerifier, AuthVerifierSalt: *user.AuthVerifierSalt}
	if !legacy.Valid() {
		return "", errors.New("invalid legacy credentials")
	}
	return "legacy", nil
}

func ParseRegistrationRecord(decoder *opaque.Deserializer, data []byte) (*message.RegistrationRecord, error) {
	record, err := decoder.RegistrationRecord(data)
	if err != nil || record.ClientPublicKey.IsIdentity() {
		return nil, ErrValidation
	}
	return record, nil
}

// Login and migration must use the same credential identifier as registration.
func LoginChallenge(server *opaque.Server, userID int64, ke1 *message.KE1, record *message.RegistrationRecord) ([]byte, []byte, error) {
	ke2, output, err := server.GenerateKE2(ke1, &opaque.ClientRecord{
		RegistrationRecord:   record,
		CredentialIdentifier: []byte(strconv.FormatInt(userID, 10)),
	})
	if err != nil {
		return nil, nil, response.InternalServerError("failed to generate OPAQUE KE2")
	}
	return ke2.Serialize(), output.ClientMAC, nil
}

func VerifyLogin(server *opaque.Server, proof, expectedMAC []byte) error {
	ke3, err := server.Deserialize.KE3(proof)
	if err != nil {
		return response.BadRequestError(ErrInvalidCredential.Error(), "invalid credentials")
	}
	if len(expectedMAC) != len(ke3.ClientMac) {
		return response.InternalServerError("invalid unlock state")
	}
	if err := server.LoginFinish(ke3, expectedMAC); err != nil {
		return response.BadRequestError(ErrInvalidCredential.Error(), "invalid credentials")
	}
	return nil
}
