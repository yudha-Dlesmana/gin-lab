package config

import (
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/go-playground/validator/v10"
	"github.com/spf13/viper"

	"gin-boilerplate/internal/validation"

	ut "github.com/go-playground/universal-translator"
)

const (
	FailModeOpen   = "open"
	FailModeClosed = "closed"
)

type Config struct {
	App       AppConfig
	Startup   StartupConfig
	Shutdown  ShutdownConfig
	Http      HttpConfig
	Outbound  OutboundConfig
	Tracing   TracingConfig
	Profiling ProfilingConfig
	Auth      AuthConfig
	RateLimit RateLimitConfig
	Postgres  PostgresConfig
	Redis     RedisConfig
	RabbitMQ  RabbitConfig
	Minio     MinioConfig

	// scaffold:drop-begin
	Settlement SettlementConfig
	// scaffold:drop-end
}

type AppConfig struct {
	Name      string `mapstructure:"SERVICE_NAME" validate:"required"`
	Version   string `validate:"required"`
	Env       string `mapstructure:"ENV" validate:"required,oneof=development production"`
	LogLevel  string `mapstructure:"LOG_LEVEL" validate:"required,oneof=debug info warn error"`
	Port      string `mapstructure:"PORT" validate:"required,numeric"`
	AdminPort string `mapstructure:"ADMIN_PORT" validate:"required,numeric,nefield=Port"`
}
type StartupConfig struct {
	Timeout time.Duration `mapstructure:"STARTUP_TIMEOUT" validate:"required,gtedur=1s"`
}
type ShutdownConfig struct {
	DrainDelay time.Duration `mapstructure:"SHUTDOWN_DRAIN_DELAY" validate:"gtedur=0s,ltefield=Timeout"`
	Timeout    time.Duration `mapstructure:"SHUTDOWN_TIMEOUT" validate:"required,gtedur=1s"`
}
type HttpConfig struct {
	ReadHeaderTimeout time.Duration `mapstructure:"HTTP_READ_HEADER_TIMEOUT" validate:"required,gtedur=1s,ltefield=ReadTimeout"`
	ReadTimeout       time.Duration `mapstructure:"HTTP_READ_TIMEOUT" validate:"required,gtedur=1s"`
	WriteTimeout      time.Duration `mapstructure:"HTTP_WRITE_TIMEOUT" validate:"required,gtedur=1s,gtefield=ReadTimeout"`
	HandlerTimeout    time.Duration `mapstructure:"HTTP_HANDLER_TIMEOUT" validate:"required,gtedur=1s,ltfield=WriteTimeout"`
	IdleTimeout       time.Duration `mapstructure:"HTTP_IDLE_TIMEOUT" validate:"required,gtedur=1s"`
	MaxHeaderBytes    int           `mapstructure:"HTTP_MAX_HEADER_BYTES" validate:"required,gte=4096"`
	MaxBodyBytes      int64         `mapstructure:"HTTP_MAX_BODY_BYTES" validate:"required,gte=1024"`
	TrustedProxies    []string      `mapstructure:"TRUSTED_PROXIES" validate:"omitempty,dive,cidr,ne=0.0.0.0/0,ne=::/0"`
}
type OutboundConfig struct {
	Timeout         time.Duration `mapstructure:"OUTBOUND_TIMEOUT" validate:"required,gtedur=100ms"`
	MaxAttempts     int           `mapstructure:"OUTBOUND_MAX_ATTEMPTS" validate:"gte=1,lte=5"`
	RetryBaseDelay  time.Duration `mapstructure:"OUTBOUND_RETRY_BASE_DELAY" validate:"required,gtedur=10ms"`
	BreakerFailures uint32        `mapstructure:"OUTBOUND_BREAKER_FAILURES" validate:"gte=1"`
	BreakerReset    time.Duration `mapstructure:"OUTBOUND_BREAKER_RESET" validate:"required,gtedur=1s"`
}

// scaffold:drop-begin
type SettlementConfig struct {
	URL string `mapstructure:"SETTLEMENT_URL" validate:"omitempty,http_url"`
}

// scaffold:drop-end
type TracingConfig struct {
	Endpoint    string  `mapstructure:"TRACING_ENDPOINT" validate:"omitempty,http_url"`
	SampleRatio float64 `mapstructure:"TRACING_SAMPLE_RATIO" validate:"gte=0,lte=1"`
}
type ProfilingConfig struct {
	BlockProfileRate     int `mapstructure:"PPROF_BLOCK_PROFILE_RATE" validate:"gte=0"`
	MutexProfileFraction int `mapstructure:"PPROF_MUTEX_PROFILE_FRACTION" validate:"gte=0"`
}
type AuthConfig struct {
	Enabled    bool     `mapstructure:"AUTH_ENABLED"`
	JWKSURL    string   `mapstructure:"AUTH_JWKS_URL" validate:"requiredifon=AUTH_ENABLED,excludedunlesson=AUTH_ENABLED,omitempty,http_url"`
	Issuer     string   `mapstructure:"AUTH_ISSUER" validate:"requiredifon=AUTH_ENABLED,excludedunlesson=AUTH_ENABLED"`
	Audience   string   `mapstructure:"AUTH_AUDIENCE" validate:"requiredifon=AUTH_ENABLED,excludedunlesson=AUTH_ENABLED"`
	Algorithms []string `mapstructure:"AUTH_ALGORITHMS" validate:"requiredifon=AUTH_ENABLED,excludedunlesson=AUTH_ENABLED,omitempty,dive,oneof=RS256 RS384 RS512 ES256 ES384 ES512"`
}
type RateLimitConfig struct {
	Enabled  bool   `mapstructure:"RATELIMIT_ENABLED"`
	RPS      int    `mapstructure:"RATELIMIT_RPS" validate:"requiredifon=RATELIMIT_ENABLED,excludedunlesson=RATELIMIT_ENABLED,omitempty,gte=1"`
	Burst    int    `mapstructure:"RATELIMIT_BURST" validate:"requiredifon=RATELIMIT_ENABLED,excludedunlesson=RATELIMIT_ENABLED,omitempty,gte=1"`
	FailMode string `mapstructure:"RATELIMIT_FAIL_MODE" validate:"requiredifon=RATELIMIT_ENABLED,excludedunlesson=RATELIMIT_ENABLED,omitempty,oneof=open closed"`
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
	ConnectionMaxLifeTime time.Duration `mapstructure:"POSTGRES_CONNECTION_MAX_LIFETIME" validate:"gtedur=1s"`
}
type RedisConfig struct {
	Enabled      bool          `mapstructure:"REDIS_ENABLED"`
	Host         string        `mapstructure:"REDIS_HOST" validate:"requiredifon=REDIS_ENABLED,excludedunlesson=REDIS_ENABLED"`
	Port         string        `mapstructure:"REDIS_PORT" validate:"requiredifon=REDIS_ENABLED,excludedunlesson=REDIS_ENABLED,omitempty,numeric"`
	Password     Secret        `mapstructure:"REDIS_PASSWORD" validate:"excludedunlesson=REDIS_ENABLED"`
	Db           int           `mapstructure:"REDIS_DB" validate:"excludedunlesson=REDIS_ENABLED,gte=0,lte=15"`
	DialTimeout  time.Duration `mapstructure:"REDIS_DIAL_TIMEOUT" validate:"requiredifon=REDIS_ENABLED,excludedunlesson=REDIS_ENABLED,omitempty,gtedur=10ms"`
	ReadTimeout  time.Duration `mapstructure:"REDIS_READ_TIMEOUT" validate:"requiredifon=REDIS_ENABLED,excludedunlesson=REDIS_ENABLED,omitempty,gtedur=10ms"`
	WriteTimeout time.Duration `mapstructure:"REDIS_WRITE_TIMEOUT" validate:"requiredifon=REDIS_ENABLED,excludedunlesson=REDIS_ENABLED,omitempty,gtedur=10ms"`
	PoolSize     int           `mapstructure:"REDIS_POOL_SIZE" validate:"requiredifon=REDIS_ENABLED,excludedunlesson=REDIS_ENABLED,omitempty,gte=1"`
}
type RabbitConfig struct {
	Enabled            bool          `mapstructure:"RABBITMQ_ENABLED"`
	Host               string        `mapstructure:"RABBITMQ_HOST" validate:"requiredifon=RABBITMQ_ENABLED,excludedunlesson=RABBITMQ_ENABLED"`
	Port               string        `mapstructure:"RABBITMQ_PORT" validate:"requiredifon=RABBITMQ_ENABLED,excludedunlesson=RABBITMQ_ENABLED,omitempty,numeric"`
	User               string        `mapstructure:"RABBITMQ_USER" validate:"requiredifon=RABBITMQ_ENABLED,excludedunlesson=RABBITMQ_ENABLED"`
	Password           Secret        `mapstructure:"RABBITMQ_PASSWORD" validate:"requiredifon=RABBITMQ_ENABLED,excludedunlesson=RABBITMQ_ENABLED"`
	Vhost              string        `mapstructure:"RABBITMQ_VHOST" validate:"requiredifon=RABBITMQ_ENABLED,excludedunlesson=RABBITMQ_ENABLED"`
	Exchange           string        `mapstructure:"RABBITMQ_EXCHANGE" validate:"requiredifon=RABBITMQ_ENABLED,excludedunlesson=RABBITMQ_ENABLED"`
	Queue              string        `mapstructure:"RABBITMQ_QUEUE" validate:"requiredifon=RABBITMQ_ENABLED,excludedunlesson=RABBITMQ_ENABLED"`
	Prefetch           int           `mapstructure:"RABBITMQ_PREFETCH" validate:"requiredifon=RABBITMQ_ENABLED,excludedunlesson=RABBITMQ_ENABLED,omitempty,gte=1,lte=1000"`
	PublishTimeout     time.Duration `mapstructure:"RABBITMQ_PUBLISH_TIMEOUT" validate:"requiredifon=RABBITMQ_ENABLED,excludedunlesson=RABBITMQ_ENABLED,omitempty,gtedur=100ms"`
	MaxAttempts        int           `mapstructure:"RABBITMQ_MAX_ATTEMPTS" validate:"requiredifon=RABBITMQ_ENABLED,excludedunlesson=RABBITMQ_ENABLED,omitempty,gte=1,lte=10"`
	RetryDelay         time.Duration `mapstructure:"RABBITMQ_RETRY_DELAY" validate:"requiredifon=RABBITMQ_ENABLED,excludedunlesson=RABBITMQ_ENABLED,omitempty,gtedur=100ms,ltedur=15m"`
	ReconnectBaseDelay time.Duration `mapstructure:"RABBITMQ_RECONNECT_BASE_DELAY" validate:"requiredifon=RABBITMQ_ENABLED,excludedunlesson=RABBITMQ_ENABLED,omitempty,gtedur=100ms"`
	ReconnectMaxDelay  time.Duration `mapstructure:"RABBITMQ_RECONNECT_MAX_DELAY" validate:"requiredifon=RABBITMQ_ENABLED,excludedunlesson=RABBITMQ_ENABLED,omitempty,gtefield=ReconnectBaseDelay"`
}
type MinioConfig struct {
	Enabled   bool   `mapstructure:"MINIO_ENABLED"`
	Endpoint  string `mapstructure:"MINIO_ENDPOINT" validate:"requiredifon=MINIO_ENABLED,excludedunlesson=MINIO_ENABLED"`
	AccessKey string `mapstructure:"MINIO_ACCESS_KEY" validate:"requiredifon=MINIO_ENABLED,excludedunlesson=MINIO_ENABLED"`
	SecretKey Secret `mapstructure:"MINIO_SECRET_KEY" validate:"requiredifon=MINIO_ENABLED,excludedunlesson=MINIO_ENABLED"`
	Bucket    string `mapstructure:"MINIO_BUCKET" validate:"requiredifon=MINIO_ENABLED,excludedunlesson=MINIO_ENABLED"`
	UseSSL    string `mapstructure:"MINIO_USE_SSL" validate:"requiredifon=MINIO_ENABLED,excludedunlesson=MINIO_ENABLED,omitempty,oneof=true false"`
}

func (c AppConfig) Addr() string {
	return ":" + c.Port
}
func (c AppConfig) AdminAddr() string {
	return ":" + c.AdminPort
}
func (c AppConfig) IsProduction() bool  { return c.Env == "production" }
func (c AppConfig) IsDevelopment() bool { return c.Env == "development" }
func (c AppConfig) GinMode() string {
	if c.IsDevelopment() {
		return gin.DebugMode
	}
	return gin.ReleaseMode
}

func (p PostgresConfig) dsn(scheme string) string {
	u := url.URL{
		Scheme:   scheme,
		User:     url.UserPassword(p.User, p.Password.Reveal()),
		Host:     net.JoinHostPort(p.Host, p.Port),
		Path:     p.Name,
		RawQuery: url.Values{"sslmode": {p.SSLMode}}.Encode(),
	}
	return u.String()
}
func (p PostgresConfig) DSN() string        { return p.dsn("postgres") }
func (p PostgresConfig) MigrateDSN() string { return p.dsn("pgx5") }

func (r RedisConfig) Addr() string {
	return net.JoinHostPort(r.Host, r.Port)
}

func (m MinioConfig) Secure() bool { return m.UseSSL == "true" }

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

const tagOutboundBudget = "outboundbudget"

func outboundBudgetFitsHandlerTimeout(sl validator.StructLevel) {
	c := sl.Current().Interface().(Config)
	worst := time.Duration(c.Outbound.MaxAttempts) * c.Outbound.Timeout
	for i := 1; i < c.Outbound.MaxAttempts; i++ {
		worst += c.Outbound.RetryBaseDelay << (i - 1)
	}

	if worst >= c.Http.HandlerTimeout {
		sl.ReportError(c.Outbound.Timeout, "OUTBOUND_TIMEOUT", "Timeout", tagOutboundBudget, worst.String())
	}
}

const tagRateLimitNeedsRedis = "ratelimitneedsredis"

func rateLimitRequiresRedis(sl validator.StructLevel) {
	c := sl.Current().Interface().(Config)
	if c.RateLimit.Enabled && !c.Redis.Enabled {
		sl.ReportError(
			c.RateLimit.Enabled,
			"RATELIMIT_ENABLED",
			"Enabled",
			tagRateLimitNeedsRedis,
			"",
		)
	}
}

const tagTracingNeedsEndpoint = "tracingneedsendpoint"

func samplingRequiresTracingEndpoint(sl validator.StructLevel) {
	c := sl.Current().Interface().(Config)
	if c.Tracing.SampleRatio > 0 && c.Tracing.Endpoint == "" {
		sl.ReportError(
			c.Tracing.Endpoint,
			"TRACING_ENDPOINT",
			"Endpoint",
			tagTracingNeedsEndpoint,
			"",
		)
	}
}

func configInvariants(sl validator.StructLevel) {
	outboundBudgetFitsHandlerTimeout(sl)
	rateLimitRequiresRedis(sl)
	samplingRequiresTracingEndpoint(sl)
}

func Load(version string) (Config, error) {
	vi := viper.New()

	vi.SetConfigFile(".env")
	vi.SetConfigType("env")
	if err := vi.ReadInConfig(); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return Config{}, fmt.Errorf("read .env: %w", err)
	}

	vi.AutomaticEnv()

	val, trans, err := validation.New("mapstructure")
	if err != nil {
		return Config{}, err
	}
	val.RegisterStructValidation(configInvariants, Config{})
	if err := validation.RegisterMessage(val, trans, tagOutboundBudget,
		"{0}: worst-case outbound budget({1}) must be less than HTTP_HANDLER_TIMEOUT"); err != nil {
		return Config{}, err
	}
	if err = validation.RegisterMessage(val, trans, tagRateLimitNeedsRedis,
		"{0}: rate limiting needs REDIS_ENABLED=true"); err != nil {
		return Config{}, err
	}
	if err = validation.RegisterMessage(val, trans, tagTracingNeedsEndpoint,
		"{0}: a sample ratio above 0 needs a collector to export to"); err != nil {
		return Config{}, err
	}

	vi.SetDefault("SERVICE_NAME", "gin-boilerplate")
	vi.SetDefault("ENV", "development")
	vi.SetDefault("LOG_LEVEL", "info")
	vi.SetDefault("PORT", "4041")
	vi.SetDefault("ADMIN_PORT", "4040")

	vi.SetDefault("STARTUP_TIMEOUT", "10s")

	vi.SetDefault("HTTP_READ_HEADER_TIMEOUT", "5s")
	vi.SetDefault("HTTP_READ_TIMEOUT", "15s")
	vi.SetDefault("HTTP_WRITE_TIMEOUT", "20s")
	vi.SetDefault("HTTP_HANDLER_TIMEOUT", "18s")
	vi.SetDefault("HTTP_IDLE_TIMEOUT", "60s")
	vi.SetDefault("HTTP_MAX_HEADER_BYTES", 1<<20)
	vi.SetDefault("HTTP_MAX_BODY_BYTES", 8<<20)

	vi.SetDefault("OUTBOUND_TIMEOUT", "5s")
	vi.SetDefault("OUTBOUND_MAX_ATTEMPTS", "3")
	vi.SetDefault("OUTBOUND_RETRY_BASE_DELAY", "100ms")
	vi.SetDefault("OUTBOUND_BREAKER_FAILURES", "5")
	vi.SetDefault("OUTBOUND_BREAKER_RESET", "30s")

	vi.SetDefault("TRACING_SAMPLE_RATIO", 0.0)

	vi.SetDefault("PPROF_BLOCK_PROFILE_RATE", 0)
	vi.SetDefault("PPROF_MUTEX_PROFILE_FRACTION", 0)

	vi.SetDefault("SHUTDOWN_DRAIN_DELAY", "5s")
	vi.SetDefault("SHUTDOWN_TIMEOUT", "30s")

	vi.SetDefault("AUTH_ENABLED", false)

	vi.SetDefault("RATELIMIT_ENABLED", false)

	vi.SetDefault("POSTGRES_HOST", "localhost")
	vi.SetDefault("POSTGRES_PORT", "5432")
	vi.SetDefault("POSTGRES_NAME", "boilerplate")
	vi.SetDefault("POSTGRES_SSL_MODE", "disable")
	vi.SetDefault("POSTGRES_MAX_OPEN_CONNECTIONS", 25)
	vi.SetDefault("POSTGRES_MAX_IDLE_CONNECTIONS", 5)
	vi.SetDefault("POSTGRES_CONNECTION_MAX_LIFETIME", "5m")

	vi.SetDefault("REDIS_ENABLED", false)

	vi.SetDefault("RABBITMQ_ENABLED", false)

	vi.SetDefault("MINIO_ENABLED", false)

	cfg := Config{
		App: AppConfig{
			Name:      vi.GetString("SERVICE_NAME"),
			Version:   version,
			Env:       vi.GetString("ENV"),
			LogLevel:  vi.GetString("LOG_LEVEL"),
			Port:      vi.GetString("PORT"),
			AdminPort: vi.GetString("ADMIN_PORT"),
		},
		Startup: StartupConfig{
			Timeout: vi.GetDuration("STARTUP_TIMEOUT"),
		},
		Shutdown: ShutdownConfig{
			DrainDelay: vi.GetDuration("SHUTDOWN_DRAIN_DELAY"),
			Timeout:    vi.GetDuration("SHUTDOWN_TIMEOUT"),
		},
		Http: HttpConfig{
			ReadHeaderTimeout: vi.GetDuration("HTTP_READ_HEADER_TIMEOUT"),
			ReadTimeout:       vi.GetDuration("HTTP_READ_TIMEOUT"),
			WriteTimeout:      vi.GetDuration("HTTP_WRITE_TIMEOUT"),
			HandlerTimeout:    vi.GetDuration("HTTP_HANDLER_TIMEOUT"),
			IdleTimeout:       vi.GetDuration("HTTP_IDLE_TIMEOUT"),
			MaxHeaderBytes:    vi.GetInt("HTTP_MAX_HEADER_BYTES"),
			MaxBodyBytes:      vi.GetInt64("HTTP_MAX_BODY_BYTES"),
			TrustedProxies:    vi.GetStringSlice("TRUSTED_PROXIES"),
		},
		Outbound: OutboundConfig{
			Timeout:         vi.GetDuration("OUTBOUND_TIMEOUT"),
			MaxAttempts:     vi.GetInt("OUTBOUND_MAX_ATTEMPTS"),
			RetryBaseDelay:  vi.GetDuration("OUTBOUND_RETRY_BASE_DELAY"),
			BreakerFailures: vi.GetUint32("OUTBOUND_BREAKER_FAILURES"),
			BreakerReset:    vi.GetDuration("OUTBOUND_BREAKER_RESET"),
		},
		// scaffold:drop-begin
		Settlement: SettlementConfig{
			URL: vi.GetString("SETTLEMENT_URL"),
		},
		// scaffold:drop-end
		Profiling: ProfilingConfig{
			BlockProfileRate:     vi.GetInt("PPROF_BLOCK_PROFILE_RATE"),
			MutexProfileFraction: vi.GetInt("PPROF_MUTEX_PROFILE_FRACTION"),
		},
		Tracing: TracingConfig{
			Endpoint:    vi.GetString("TRACING_ENDPOINT"),
			SampleRatio: vi.GetFloat64("TRACING_SAMPLE_RATIO"),
		},
		Auth: AuthConfig{
			Enabled:    vi.GetBool("AUTH_ENABLED"),
			JWKSURL:    vi.GetString("AUTH_JWKS_URL"),
			Issuer:     vi.GetString("AUTH_ISSUER"),
			Audience:   vi.GetString("AUTH_AUDIENCE"),
			Algorithms: vi.GetStringSlice("AUTH_ALGORITHMS"),
		},
		RateLimit: RateLimitConfig{
			Enabled:  vi.GetBool("RATELIMIT_ENABLED"),
			RPS:      vi.GetInt("RATELIMIT_RPS"),
			Burst:    vi.GetInt("RATELIMIT_BURST"),
			FailMode: vi.GetString("RATELIMIT_FAIL_MODE"),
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
			Enabled:      vi.GetBool("REDIS_ENABLED"),
			Host:         vi.GetString("REDIS_HOST"),
			Port:         vi.GetString("REDIS_PORT"),
			Password:     Secret(vi.GetString("REDIS_PASSWORD")),
			Db:           vi.GetInt("REDIS_DB"),
			DialTimeout:  vi.GetDuration("REDIS_DIAL_TIMEOUT"),
			ReadTimeout:  vi.GetDuration("REDIS_READ_TIMEOUT"),
			WriteTimeout: vi.GetDuration("REDIS_WRITE_TIMEOUT"),
			PoolSize:     vi.GetInt("REDIS_POOL_SIZE"),
		},
		RabbitMQ: RabbitConfig{
			Enabled:            vi.GetBool("RABBITMQ_ENABLED"),
			Host:               vi.GetString("RABBITMQ_HOST"),
			Port:               vi.GetString("RABBITMQ_PORT"),
			User:               vi.GetString("RABBITMQ_USER"),
			Password:           Secret(vi.GetString("RABBITMQ_PASSWORD")),
			Vhost:              vi.GetString("RABBITMQ_VHOST"),
			Exchange:           vi.GetString("RABBITMQ_EXCHANGE"),
			Queue:              vi.GetString("RABBITMQ_QUEUE"),
			Prefetch:           vi.GetInt("RABBITMQ_PREFETCH"),
			PublishTimeout:     vi.GetDuration("RABBITMQ_PUBLISH_TIMEOUT"),
			MaxAttempts:        vi.GetInt("RABBITMQ_MAX_ATTEMPTS"),
			RetryDelay:         vi.GetDuration("RABBITMQ_RETRY_DELAY"),
			ReconnectBaseDelay: vi.GetDuration("RABBITMQ_RECONNECT_BASE_DELAY"),
			ReconnectMaxDelay:  vi.GetDuration("RABBITMQ_RECONNECT_MAX_DELAY"),
		},
		Minio: MinioConfig{
			Enabled:   vi.GetBool("MINIO_ENABLED"),
			Endpoint:  vi.GetString("MINIO_ENDPOINT"),
			AccessKey: vi.GetString("MINIO_ACCESS_KEY"),
			SecretKey: Secret(vi.GetString("MINIO_SECRET_KEY")),
			Bucket:    vi.GetString("MINIO_BUCKET"),
			UseSSL:    vi.GetString("MINIO_USE_SSL"),
		},
	}
	if err := cfg.validate(val, trans); err != nil {
		return Config{}, err
	}

	return cfg, nil
}
