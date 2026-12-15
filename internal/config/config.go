package config

import (
	"log/slog"
	"os"
)

type Config struct {
	Port              string
	DBPath            string
	UpstreamURL       string
	RateLimitEnabled  string // e.g., "true" or "false"
	RequestsPerSecond string
	Burst             string
	PublicURL         string // external URL the proxy is served under, if behind a reverse proxy
	CookieSecure      string // force Secure flag on cookies, e.g., "true" or "false"
	TrustedProxies    string // comma-separated proxy IPs/CIDRs trusted for ClientIP
	CSRFSecret        string // shared HMAC secret for CSRF tokens; random per process when unset
}

func Load() (*Config, error) {
	return &Config{
		Port:              checkEnv("PROXY_PORT", "4112"),
		DBPath:            checkEnv("PROXY_DB", "./koito_proxy.db"),
		UpstreamURL:       checkEnv("KOITO_URL", "http://localhost:4110"),
		RateLimitEnabled:  checkEnv("RATE_LIMIT_ENABLED", "true"),
		RequestsPerSecond: checkEnv("REQUESTS_PER_SECOND", "10"),
		Burst:             checkEnv("RATE_BURST", "20"),
		PublicURL:         checkEnv("KOITO_PUBLIC_URL", ""),
		CookieSecure:      checkEnv("COOKIE_SECURE", "false"),
		TrustedProxies:    checkEnv("TRUSTED_PROXIES", ""),
		CSRFSecret:        checkEnv("CSRF_SECRET", ""),
	}, nil
}

func checkEnv(key string, defaultValue string) string {
	val := os.Getenv(key)
	if val == "" {
		slog.Info("environment variable '" + key + "' is not set, using default value")
		return defaultValue
	}
	return val
}
