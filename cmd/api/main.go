package main

import (
	"log"
	"net/http"

	"lockbox/internal/app/auth"
	authapp "lockbox/internal/app/auth/application"
	authrest "lockbox/internal/app/auth/delivery/rest"

	userapp "lockbox/internal/app/user/application"
	userrest "lockbox/internal/app/user/delivery/rest"

	vaultapp "lockbox/internal/app/vault/application"
	vaultrest "lockbox/internal/app/vault/delivery/rest"

	opaquemigration "lockbox/internal/app/workflow/opaque_migration"
	"lockbox/internal/app/workflow/registration"
	updateargon "lockbox/internal/app/workflow/update_argon"
	"lockbox/internal/cache"
	"lockbox/internal/config"
	"lockbox/internal/database"
	"lockbox/internal/database/repository"
	dbtx "lockbox/internal/database/transaction"
	appHttp "lockbox/internal/http"
	"lockbox/internal/http/middleware"
	"lockbox/internal/http/router"
	"lockbox/internal/http/server"
	"lockbox/internal/idgen"
	"lockbox/internal/logger"
	"lockbox/internal/security"
	"lockbox/internal/smtp"
	"lockbox/internal/storage/cloudinary"

	"go.uber.org/fx"
	"gorm.io/gorm"
)

func main() {
	configModule := fx.Module(
		"config",
		fx.Provide(
			config.NewEnv,
			config.NewConfig,
			config.NewAppConfig,
			config.NewDatabaseConfig,
			config.NewRedisConfig,
			config.NewSMTPConfig,
			config.NewJWTConfig,
			config.NewStorageConfig,
			config.NewCloudinaryConfig,
		),
	)

	infraModule := fx.Module(
		"infra",
		fx.Provide(
			idgen.NewIDGen,
			logger.NewLogger,
			security.LoadOpaqueSetup,

			smtp.NewSMTPConfig,
			smtp.NewMailService,

			cloudinary.NewCloudinaryService,

			cache.NewRedisClient,
			cache.NewStore,

			database.NewPostgresConnection,
			repository.NewAuthRepository,
			repository.NewUserRepository,
			repository.NewVaultRepository,
			dbtx.NewTransactionManager,
		),
	)

	authModule := fx.Module(
		"auth",
		fx.Provide(
			authapp.NewAuthService,
			authrest.NewAuthHandler,
			auth.NewTokenManager,
		),
	)

	userModule := fx.Module(
		"user",
		fx.Provide(
			userapp.NewUserService,
			userrest.NewUserHandler,
		),
	)

	vaultModule := fx.Module(
		"vault",
		fx.Provide(
			vaultapp.NewVaultService,
			vaultrest.NewVaultHandler,
		),
	)

	workflowsModule := fx.Module(
		"workflows",
		fx.Provide(
			updateargon.NewUpdateArgon,
			opaquemigration.NewMigration,
			registration.NewRegistration,
		),
	)

	httpModule := fx.Module(
		"apphttp",
		fx.Provide(
			middleware.NewErrorMiddleware,
			middleware.NewRecoveryMiddleware,
			middleware.NewVerifyJWTMiddleware,
			middleware.NewRequestTimeoutMiddleware,
			server.NewGinEngine,
			server.NewHTTPServer,
			appHttp.NewCookieManager,
		),
	)

	app := fx.New(fx.Options(
		configModule,
		infraModule,
		httpModule,

		authModule,
		userModule,
		vaultModule,
		workflowsModule,

		fx.Invoke(
			func(_ *http.Server, _ *appHttp.CookieManager, _ *gorm.DB) {},
			router.NewRoutes,
		),
	))

	if err := app.Err(); err != nil {
		log.Fatal(err)
	}

	app.Run()
}
