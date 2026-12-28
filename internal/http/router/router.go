package router

import (
	"net/http"
	"time"

	"lockbox/internal/http/middleware"
	"lockbox/internal/http/response"

	apphttp "lockbox/internal/http"

	authrest "lockbox/internal/app/auth/delivery/rest"
	userrest "lockbox/internal/app/user/delivery/rest"
	vaultrest "lockbox/internal/app/vault/delivery/rest"

	"github.com/gin-gonic/gin"
)

func NewRoutes(
	g *gin.Engine,
	authHandler *authrest.AuthHandler,
	vaultHandler *vaultrest.VaultHandler,
	userHandler *userrest.UserHandler,
	verifyJWT *middleware.VerifyJWTMiddleware,
	requestTimeout *middleware.RequestTimeoutMiddleware,
) {
	api := g.Group("/api")
	{
		api.GET("/ping", func(c *gin.Context) {
			response.Success(c, http.StatusOK, "pong", nil)
		})
	}

	g.GET("/favicon.ico", func(c *gin.Context) {
		c.Status(http.StatusNoContent)
	})

	authAPI := api.Group("/auth")
	authAPI.Use(middleware.NewRequestTimeoutMiddleware().Handle(20 * time.Second))
	{
		authAPI.POST("/logout", verifyJWT.Handle(), authHandler.Logout)
		authAPI.POST("/request-otp", authHandler.RequestOTP)
		authAPI.POST("/verify-otp", authHandler.VerifyOTP)
		authAPI.POST("/unlock/start", verifyJWT.Handle(), authHandler.UnlockStart)
		authAPI.POST("/unlock/finish", verifyJWT.Handle(), authHandler.UnlockFinish)
		authAPI.POST("/migration/start", verifyJWT.Handle(), authHandler.MigrationStart)
		authAPI.POST("/migration/challenge", verifyJWT.Handle(), authHandler.MigrationChallenge)
		authAPI.POST("/migration/finish", verifyJWT.Handle(), authHandler.MigrationFinish)
		authAPI.POST("/refresh-token", authHandler.RefreshToken)
		authAPI.POST("/register/start", authHandler.RegistrationStart)
		authAPI.POST("/register/finish", authHandler.Register)
		authAPI.POST("/register/request-verification-link", authHandler.SendVerifyLink)
		authAPI.GET("/register/verify-email", authHandler.VerifyEmail)
		authAPI.POST("/register/session", authHandler.GetRegisterSession)
	}

	vaultAPI := api.Group("/vault")
	vaultAPI.Use(requestTimeout.Handle(5*time.Second), verifyJWT.Handle())
	{
		vaultAPI.GET("", vaultHandler.GetVault)
		vaultAPI.POST("/items", vaultHandler.CreateVaultItem)
		vaultAPI.GET("/items", vaultHandler.GetVaultItems)
		vaultAPI.GET("/items/favorites", vaultHandler.GetFavorites)
		vaultAPI.GET("/items/:id", vaultHandler.GetVaultItemByID)
		vaultAPI.PUT("/items/:id", vaultHandler.UpdateVaultItem)
		vaultAPI.POST("/items/:id/archive", vaultHandler.ArchiveVaultItem)
		vaultAPI.POST("/items/:id/unarchive", vaultHandler.UnarchiveVaultItem)
		vaultAPI.DELETE("/items/:id", vaultHandler.DeleteVaultItem)
		vaultAPI.PUT("/items/:id/favorite", vaultHandler.SetFavorite)
		vaultAPI.DELETE("/items/:id/favorite", vaultHandler.DeleteFavorite)
		vaultAPI.GET("/argon-config", vaultHandler.GetArgonConfig)
		vaultAPI.GET("/items/protection-key", vaultHandler.GetProtectionKeys)
		// The legacy tuning workflow writes auth_verifier without reauthentication.
		vaultAPI.PUT("/argon-config", func(c *gin.Context) {
			_ = c.Error(response.NewAppErr(http.StatusForbidden, "VAULT_ARGON_TUNING_DISABLED", "Argon tuning is temporarily disabled"))
		})
	}

	userAPI := api.Group("/user",
		middleware.NewRequestTimeoutMiddleware().Handle(5*time.Second),
		verifyJWT.Handle())
	{
		userAPI.GET("", userHandler.GetUser)
		userAPI.PUT("", userHandler.UpdateProfile)
		userAPI.GET("/avatar/upload-permission", userHandler.UploadAvatarPermission)
		userAPI.PATCH("/avatar", userHandler.SaveAvatarURL)
		userAPI.DELETE("/avatar", userHandler.RemoveAvatar)
	}

	g.NoRoute(func(c *gin.Context) {
		appErr := response.NotFoundError(apphttp.ErrTransport.Error(), "route not found")
		c.JSON(appErr.Status, response.Error(appErr.Status, appErr.Code, appErr.Message, appErr.Timestamp))
	})

	g.NoMethod(func(c *gin.Context) {
		appErr := response.NewAppErr(http.StatusMethodNotAllowed, apphttp.ErrTransport.Error(), "method not allowed")
		c.JSON(appErr.Status, response.Error(appErr.Status, appErr.Code, appErr.Message, appErr.Timestamp))
	})
}
