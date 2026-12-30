package config

import "time"

type AppConfig struct {
	Env                  string        `mapstructure:"env"`
	Version              string        `mapstructure:"version"`
	Port                 int           `mapstructure:"port"`
	LogLevel             string        `mapstructure:"log_level"`
	NodeID               int64         `mapstructure:"node_id"`
	GlobalRequestTimeout time.Duration `mapstructure:"global_request_timeout"`
	AllowedOrigins       []string      `mapstructure:"allowed_origins"`
	FrontendURL          string        `mapstructure:"frontend_url"`
	TrustedProxyIP       string        `mapstructure:"trusted_proxy_ip"`
	OpaqueServerID       string        `mapstructure:"opaque_server_id"`
	OpaqueSetupPath      string        `mapstructure:"opaque_setup_path"`
	OpaqueSetupSHA256    string        `mapstructure:"opaque_setup_sha256"`
}

type StorageConfig struct {
	Cloudinary CloudinaryConfig `mapstructure:"cloudinary"`
}

type CloudinaryConfig struct {
	CloudName string `mapstructure:"cloud_name"`
	APIKey    string `mapstructure:"api_key"`
	APISecret string `mapstructure:"api_secret"`
}

type DatabaseConfig struct {
	URL string `mapstructure:"url"`
}

type JWTConfig struct {
	Secret     string        `mapstructure:"secret"`
	Expired    time.Duration `mapstructure:"expired"`
	RefreshExp time.Duration `mapstructure:"refresh_exp"`
}

type RedisConfig struct {
	URL string `mapstructure:"url"`
	TLS bool   `mapstructure:"tls"`
}

type SMTPConfig struct {
	Port int    `mapstructure:"port"`
	Host string `mapstructure:"host"`
	User string `mapstructure:"user"`
	Pass string `mapstructure:"pass"`
	TLS  bool   `mapstructure:"tls"`
}

type Config struct {
	App           AppConfig
	Database      DatabaseConfig
	JWTConfig     JWTConfig
	RedisConfig   RedisConfig
	SMTPConfig    SMTPConfig
	StorageConfig StorageConfig
}

func NewConfig(env *Env) *Config {
	return &Config{
		App:           env.App,
		Database:      env.Database,
		JWTConfig:     env.JWTConfig,
		RedisConfig:   env.RedisConfig,
		SMTPConfig:    env.SMTPConfig,
		StorageConfig: env.StorageConfig,
	}
}

func NewAppConfig(cfg *Config) *AppConfig {
	return &cfg.App
}

func NewDatabaseConfig(cfg *Config) *DatabaseConfig {
	return &cfg.Database
}

func NewJWTConfig(cfg *Config) *JWTConfig {
	return &cfg.JWTConfig
}

func NewRedisConfig(cfg *Config) *RedisConfig {
	return &cfg.RedisConfig
}

func NewSMTPConfig(cfg *Config) *SMTPConfig {
	return &cfg.SMTPConfig
}

func NewStorageConfig(cfg *Config) *StorageConfig {
	return &cfg.StorageConfig
}

func NewCloudinaryConfig(cfg *Config) *CloudinaryConfig {
	return &cfg.StorageConfig.Cloudinary
}
