package security

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"lockbox/internal/config"

	"github.com/bytemare/opaque"
)

func InitOpaqueSetup(env *config.Env) error {
	if strings.TrimSpace(env.App.OpaqueServerID) == "" {
		return fmt.Errorf("app.opaque_server_id is required")
	}

	opaqueConf := opaque.DefaultConfiguration()
	secretGlobalOprfSeed := opaqueConf.GenerateOPRFSeed()
	serverPrivateKey, serverPublicKey := opaqueConf.KeyGen()

	if serverPrivateKey == nil || serverPublicKey == nil || secretGlobalOprfSeed == nil {
		return fmt.Errorf("failed to generate OPAQUE server keys")
	}

	skm := &opaque.ServerKeyMaterial{
		Identity:       []byte(env.App.OpaqueServerID),
		PrivateKey:     serverPrivateKey,
		PublicKeyBytes: serverPublicKey.Encode(),
		OPRFGlobalSeed: secretGlobalOprfSeed,
	}

	path := env.App.OpaqueSetupPath
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create OPAQUE setup directory: %w", err)
	}

	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("create OPAQUE setup: %w", err)
	}
	if _, err = file.Write(skm.Encode()); err == nil {
		err = file.Sync()
	}
	if err := errors.Join(err, file.Close()); err != nil {
		return fmt.Errorf("save OPAQUE setup: %w", errors.Join(err, os.Remove(path)))
	}
	return nil
}

func LoadOpaqueSetup(env *config.Env) (*opaque.Server, error) {
	data, err := os.ReadFile(env.App.OpaqueSetupPath)
	if err != nil {
		return nil, fmt.Errorf("read OPAQUE setup: %w", err)
	}
	if expected := env.App.OpaqueSetupSHA256; expected != "" {
		if !strings.EqualFold(expected, fmt.Sprintf("%x", sha256.Sum256(data))) {
			return nil, fmt.Errorf("OPAQUE setup does not match OPAQUE_SETUP_SHA256")
		}
	}

	conf := opaque.DefaultConfiguration()
	skm, err := conf.DecodeServerKeyMaterial(data)
	if err != nil {
		return nil, fmt.Errorf("decode OPAQUE setup: %w", err)
	}
	if len(skm.OPRFGlobalSeed) == 0 {
		return nil, fmt.Errorf("OPAQUE setup is missing the global OPRF seed")
	}
	if string(skm.Identity) != env.App.OpaqueServerID {
		return nil, fmt.Errorf("OPAQUE setup identity does not match OPAQUE_SERVER_ID")
	}

	server, err := conf.Server()
	if err != nil {
		return nil, fmt.Errorf("create OPAQUE server: %w", err)
	}

	if err := server.SetKeyMaterial(skm); err != nil {
		return nil, fmt.Errorf("set OPAQUE key material: %w", err)
	}

	return server, nil
}
