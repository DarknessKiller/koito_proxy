package auth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"koito_proxy/internal/config"
	"koito_proxy/internal/response"
	"koito_proxy/internal/routeutil"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

type KoitoAuth struct {
	config     *config.Config
	cache      *Cache
	httpClient *http.Client
}

func NewKoitoAuth(cfg *config.Config, cache *Cache, httpClient *http.Client) *KoitoAuth {
	return &KoitoAuth{config: cfg, cache: cache, httpClient: httpClient}
}

func (a *KoitoAuth) Middleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		session, err := c.Cookie("koito_session")
		if err != nil || session == "" {
			slog.Warn("missing koito_session cookie", "error", err, "path", c.Request.URL.Path)
			response.RespondUnauthorized(c, response.ErrMissingKoitoSession)
			c.Abort()
			return
		}

		if ok, found := a.cache.Get(session); found && ok {
			setCSRFCookie(c)
			c.Next()
			return
		}

		if !a.validateUpstream(c.Request.Context(), session) {
			slog.Warn("koito session validation failed", "path", c.Request.URL.Path)
			response.RespondUnauthorized(c, response.ErrInvalidKoitoSession)
			c.Abort()
			return
		}

		a.cache.Set(session, 15*time.Minute)
		setCSRFCookie(c)
		c.Next()
	}
}

const csrfCookieName = "koito_csrf"
const csrfHeaderName = "X-CSRF-Token"

func setCSRFCookie(c *gin.Context) {
	token := ""
	if existing, err := c.Cookie(csrfCookieName); err == nil && validCSRFToken(existing) {
		token = existing
	}
	if token == "" {
		token = newCSRFToken()
		if token == "" {
			return
		}
	}

	secure := c.Request.TLS != nil || strings.EqualFold(c.GetHeader("X-Forwarded-Proto"), "https")
	c.SetSameSite(http.SameSiteStrictMode)
	c.SetCookie(csrfCookieName, token, 0, "/", "", secure, false)
}

// RequireCSRF validates double-submit tokens on state-changing requests.
// Use after KoitoAuth.Middleware, which issues the koito_csrf cookie.
func (a *KoitoAuth) RequireCSRF() gin.HandlerFunc {
	return func(c *gin.Context) {
		switch c.Request.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			c.Next()
			return
		}

		cookieToken, err := c.Cookie(csrfCookieName)
		headerToken := c.GetHeader(csrfHeaderName)
		if err != nil || cookieToken == "" || headerToken == "" ||
			subtle.ConstantTimeCompare([]byte(cookieToken), []byte(headerToken)) != 1 {
			slog.Warn("csrf validation failed", "path", c.Request.URL.Path)
			c.AbortWithStatusJSON(http.StatusForbidden, response.ErrorResponse{Error: "invalid_csrf_token"})
			return
		}

		c.Next()
	}
}

func newCSRFToken() string {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		slog.Error("failed to generate csrf token", "error", err)
		return ""
	}
	return hex.EncodeToString(buf)
}

func validCSRFToken(token string) bool {
	if len(token) != 64 {
		return false
	}
	_, err := hex.DecodeString(token)
	return err == nil
}

// RequireSameOrigin rejects state-changing requests whose Origin/Referer
// does not match the request host. For browser endpoints we do not control.
func (a *KoitoAuth) RequireSameOrigin() gin.HandlerFunc {
	return func(c *gin.Context) {
		switch c.Request.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			c.Next()
			return
		}

		source := c.GetHeader("Origin")
		if source == "" {
			source = c.GetHeader("Referer")
		}

		if source == "" || !sameHost(source, c.Request.Host) {
			slog.Warn("same-origin validation failed", "path", c.Request.URL.Path)
			c.AbortWithStatusJSON(http.StatusForbidden, response.ErrorResponse{Error: "invalid_origin"})
			return
		}

		c.Next()
	}
}

func sameHost(rawURL, host string) bool {
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return false
	}
	return strings.EqualFold(u.Host, host)
}

func (a *KoitoAuth) validateUpstream(ctx context.Context, token string) bool {
	pathBuilder := newAPIPathBuilder()
	targetURL, err := a.targetURL(pathBuilder.KoitoAuthorization())
	if err != nil {
		slog.Error("failed to build koito auth URL", "error", err)
		return false
	}

	req, err := http.NewRequest("GET", targetURL.String(), nil)
	if err != nil {
		slog.Error("failed to create koito auth request", "error", err)
		return false
	}

	req.AddCookie(&http.Cookie{
		Name:  "koito_session",
		Value: token,
	})

	resp, err := a.httpClient.Do(req.WithContext(ctx))
	if err != nil {
		slog.Error("failed to validate koito session upstream", "error", err)
		return false
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusOK {
		return true
	}

	slog.Warn("koito validation failed with upstream", "status", resp.StatusCode)
	return false
}

func (a *KoitoAuth) targetURL(apiPath routeutil.APIPath) (*url.URL, error) {
	return apiPath.URL(a.config.UpstreamURL)
}
