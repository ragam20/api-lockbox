package rest

import (
	"encoding/json"
	"io"
	"net"
	"net/http"

	"lockbox/internal/app/auth"
	opaquemigration "lockbox/internal/app/workflow/opaque_migration"
	apphttp "lockbox/internal/http"
	"lockbox/internal/http/handler/helper"
	"lockbox/internal/http/request"
	"lockbox/internal/http/response"

	"github.com/gin-gonic/gin"
	"github.com/gin-gonic/gin/binding"
)

func (h *AuthHandler) MigrationStart(c *gin.Context) {
	var req request.MigrationStartRequest
	session, err := h.migrationRequest(c, &req)
	if err != nil {
		_ = c.Error(err)
		return
	}
	result, err := h.migration.Start(c.Request.Context(), opaquemigration.StartInput{
		Session:         session,
		AuthVerifier:    req.AuthVerifier,
		RegisterRequest: req.RegisterRequest,
	})
	if err != nil {
		_ = c.Error(err)
		return
	}
	response.Success(c, http.StatusOK, "migration started", result)
}

func (h *AuthHandler) MigrationChallenge(c *gin.Context) {
	var req request.MigrationChallengeRequest
	session, err := h.migrationRequest(c, &req)
	if err != nil {
		_ = c.Error(err)
		return
	}
	result, err := h.migration.Challenge(c.Request.Context(), opaquemigration.ChallengeInput{
		Session:            session,
		MigrationID:        req.MigrationID,
		RegistrationRecord: req.RegistrationRecord,
		UnlockStartRequest: req.UnlockStartRequest,
	})
	if err != nil {
		_ = c.Error(err)
		return
	}
	response.Success(c, http.StatusOK, "migration challenge", result)
}

func (h *AuthHandler) MigrationFinish(c *gin.Context) {
	var req request.UnlockFinishRequest
	session, err := h.migrationRequest(c, &req)
	if err != nil {
		_ = c.Error(err)
		return
	}
	result, err := h.migration.Finish(c.Request.Context(), opaquemigration.FinishInput{
		Session:            session,
		UnlockID:           req.UnlockID,
		FinishLoginRequest: req.FinishLoginRequest,
	})
	if err != nil {
		_ = c.Error(err)
		return
	}
	response.Success(c, http.StatusOK, "migration completed", result)
}

func (h *AuthHandler) migrationRequest(c *gin.Context, body any) (opaquemigration.Session, error) {
	c.Header("Cache-Control", "no-store")
	userID, err := helper.UserIDFromContext(c)
	if err != nil {
		return opaquemigration.Session{}, err
	}
	// Only trust forwarded HTTPS from the configured TLS terminator.
	if c.Request.TLS == nil && h.appConfig.Env != "development" {
		host, _, err := net.SplitHostPort(c.Request.RemoteAddr)
		proxy := net.ParseIP(h.appConfig.TrustedProxyIP)
		if err != nil || proxy == nil || !proxy.Equal(net.ParseIP(host)) || c.GetHeader("X-Forwarded-Proto") != "https" {
			return opaquemigration.Session{}, response.ForbiddenError("HTTPS required for migration")
		}
	}

	decoder := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 4096))
	decoder.DisallowUnknownFields()
	if c.ContentType() != gin.MIMEJSON || decoder.Decode(body) != nil ||
		decoder.Decode(new(any)) != io.EOF || binding.Validator.ValidateStruct(body) != nil {
		return opaquemigration.Session{}, response.BadRequestError(auth.ErrValidation.Error(), "invalid migration request")
	}
	token, _ := c.Cookie(apphttp.RefreshTokenCookieName())
	return opaquemigration.Session{UserID: userID, RefreshToken: token}, nil
}
