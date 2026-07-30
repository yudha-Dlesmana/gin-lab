package config

import (
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/url"
	"reflect"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/go-playground/locales/en"
	ut "github.com/go-playground/universal-translator"
	"github.com/go-playground/validator/v10"
	entrans "github.com/go-playground/validator/v10/translations/en"
	"github.com/spf13/viper"
)

type Config struct {
	App      AppConfig
	Postgres PostgresConfig
	Redis    RedisConfig
	Minio    MinioConfig
}

type AppConfig struct {
	Env  string `mapstructure:"ENV" validate:"required,oneof=development production"`
	Port string `mapstructure:"PORT" validate:"required,numeric"`
}

type Secret string

func (s Secret) String() string               { return "[REDACTED]" }
func (s Secret) GoString() string             { return "[REDACTED]" }
func (s Secret) MarshalJSON() ([]byte, error) { return []byte(`"[REDACTED]"`), nil }
func (s Secret) Reveal() string               { return string(s) }

type PostgresConfig struct {
	Host                  string        `mapstructure:"POSTGRES_HOST" validate:"required"`
	Port                  string        `mapstructure:"POSTGRES_PORT" validate:"required,numeric"`
	Name                  string        `mapstructure:"POSTGRES_NAME" validate:"required"`
	User                  string        `mapstructure:"POSTGRES_USER" validate:"required"`
	Password              Secret        `mapstructure:"POSTGRES_PASSWORD" validate:"required"`
	SSLMode               string        `mapstructure:"POSTGRES_SSL_MODE" validate:"required,oneof=disable require verify-ca verify-full"`
	MaxOpenConnections    int           `mapstructure:"POSTGRES_MAX_OPEN_CONNECTIONS" validate:"gte=1"`
	MaxIdleConnections    int           `mapstructure:"POSTGRES_MAX_IDLE_CONNECTIONS" validate:"gte=0,ltefield=MaxOpenConnections"`
	ConnectionMaxLifeTime time.Duration `mapstructure:"POSTGRES_CONNECTION_MAX_LIFETIME" validate:"gte=1s"`
}

type RedisConfig struct {
	Host     string `mapstructure:"REDIS_HOST" validate:"required"`
	Port     string `mapstructure:"REDIS_PORT" validate:"required,numeric"`
	Password Secret `mapstructure:"REDIS_PASSWORD"`
	Db       int    `mapstructure:"REDIS_DB" validate:"gte=0,lte=15"`
}

type MinioConfig struct {
	Endpoint  string `mapstructure:"MINIO_ENDPOINT" validate:"required"`
	AccessKey string `mapstructure:"MINIO_ACCESS_KEY" validate:"required"`
	SecretKey Secret `mapstructure:"MINIO_SECRET_KEY" validate:"required"`
	Bucket    string `mapstructure:"MINIO_BUCKET" validate:"required"`
	UseSSL    bool   `mapstructure:"MINIO_USE_SSL"`
}

func (c AppConfig) Addr() string {
	return ":" + c.Port
}
func (c AppConfig) IsProduction() bool  { return c.Env == "production" }
func (c AppConfig) IsDevelopment() bool { return c.Env == "development" }
func (c AppConfig) GinMode() string {
	if c.IsDevelopment() {
		return gin.DebugMode
	}
	return gin.ReleaseMode
}

func (p PostgresConfig) DSN() string {
	u := url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(p.User, p.Password.Reveal()),
		Host:     net.JoinHostPort(p.Host, p.Port),
		Path:     p.Name,
		RawQuery: url.Values{"sslmode": {p.SSLMode}}.Encode(),
	}
	return u.String()
}

func (r RedisConfig) Addr() string {
	return net.JoinHostPort(r.Host, r.Port)
}

func newValidator() (*validator.Validate, ut.Translator, error) {
	v := validator.New()

	v.RegisterTagNameFunc(func(fld reflect.StructField) string {
		name, _, _ := strings.Cut(fld.Tag.Get("mapstructure"), ",")
		if name == "" || name == "-" {
			return fld.Name
		}
		return name
	})

	locale := en.New()
	uni := ut.New(locale, locale)
	t, found := uni.GetTranslator("en")
	if !found {
		return nil, nil, errors.New("translator 'en' not found")
	}
	if err := entrans.RegisterDefaultTranslations(v, t); err != nil {
		return nil, nil, fmt.Errorf("register translations: %w", err)
	}

	return v, t, nil
}

func (c Config) validate(v *validator.Validate, trans ut.Translator) error {
	err := v.Struct(c)
	if err == nil {
		return nil
	}

	var ve validator.ValidationErrors
	if !errors.As(err, &ve) {
		return err
	}

	msgs := make([]string, 0, len(ve))
	for _, fe := range ve {
		msgs = append(msgs, " - "+fe.Translate(trans))
	}

	return fmt.Errorf("\n%s", strings.Join(msgs, "\n"))
}

func Load() (Config, error) {
	vi := viper.New()

	vi.SetConfigFile(".env")
	vi.SetConfigType("env")
	if err := vi.ReadInConfig(); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return Config{}, fmt.Errorf("read .env: %w", err)
	}

	vi.AutomaticEnv()

	val, trans, err := newValidator()
	if err != nil {
		return Config{}, err
	}

	vi.SetDefault("ENV", "development")
	vi.SetDefault("PORT", "8080")

	vi.SetDefault("POSTGRES_HOST", "localhost")
	vi.SetDefault("POSTGRES_PORT", "5432")
	vi.SetDefault("POSTGRES_NAME", "boilerplate")
	vi.SetDefault("POSTGRES_SSL_MODE", "disable")
	vi.SetDefault("POSTGRES_MAX_OPEN_CONNECTIONS", 25)
	vi.SetDefault("POSTGRES_MAX_IDLE_CONNECTIONS", 5)
	vi.SetDefault("POSTGRES_CONNECTION_MAX_LIFETIME", "5m")

	vi.SetDefault("REDIS_HOST", "localhost")
	vi.SetDefault("REDIS_PORT", "6379")
	vi.SetDefault("REDIS_DB", "0")

	vi.SetDefault("MINIO_ENDPOINT", "localhost:9000")
	vi.SetDefault("MINIO_BUCKET", "boilerplate")
	vi.SetDefault("MINIO_USE_SSL", "false")

	cfg := Config{
		App: AppConfig{
			Env:  vi.GetString("ENV"),
			Port: vi.GetString("PORT"),
		},
		Postgres: PostgresConfig{
			Host:                  vi.GetString("POSTGRES_HOST"),
			Port:                  vi.GetString("POSTGRES_PORT"),
			Name:                  vi.GetString("POSTGRES_NAME"),
			User:                  vi.GetString("POSTGRES_USER"),
			Password:              Secret(vi.GetString("POSTGRES_PASSWORD")),
			SSLMode:               vi.GetString("POSTGRES_SSL_MODE"),
			MaxOpenConnections:    vi.GetInt("POSTGRES_MAX_OPEN_CONNECTIONS"),
			MaxIdleConnections:    vi.GetInt("POSTGRES_MAX_IDLE_CONNECTIONS"),
			ConnectionMaxLifeTime: vi.GetDuration("POSTGRES_CONNECTION_MAX_LIFETIME"),
		},
		Redis: RedisConfig{
			Host:     vi.GetString("REDIS_HOST"),
			Port:     vi.GetString("REDIS_PORT"),
			Password: Secret(vi.GetString("REDIS_PASSWORD")),
			Db:       vi.GetInt("REDIS_DB"),
		},
		Minio: MinioConfig{
			Endpoint:  vi.GetString("MINIO_ENDPOINT"),
			AccessKey: vi.GetString("MINIO_ACCESS_KEY"),
			SecretKey: Secret(vi.GetString("MINIO_SECRET_KEY")),
			Bucket:    vi.GetString("MINIO_BUCKET"),
			UseSSL:    vi.GetBool("MINIO_USE_SSL"),
		},
	}
	if err := cfg.validate(val, trans); err != nil {
		return Config{}, err
	}

	return cfg, nil
}
