package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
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
	csrfSecret []byte
}

func NewKoitoAuth(cfg *config.Config, cache *Cache, httpClient *http.Client) *KoitoAuth {
	secret := []byte(cfg.CSRFSecret)
	if len(secret) < 32 {
		if len(secret) > 0 {
			slog.Warn("CSRF_SECRET shorter than 32 bytes, using random per-process secret")
		}
		secret = make([]byte, 32)
		if _, err := rand.Read(secret); err != nil {
			panic("failed to generate csrf secret: " + err.Error())
		}
	}
	return &KoitoAuth{config: cfg, cache: cache, httpClient: httpClient, csrfSecret: secret}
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

		if ok, found := a.cache.Get(koitoCachePrefix + session); found && ok {
			a.setCSRFCookie(c, session)
			c.Next()
			return
		}

		if !a.validateUpstream(c.Request.Context(), session) {
			slog.Warn("koito session validation failed", "path", c.Request.URL.Path)
			response.RespondUnauthorized(c, response.ErrInvalidKoitoSession)
			c.Abort()
			return
		}

		a.cache.Set(koitoCachePrefix+session, 5*time.Minute)
		a.setCSRFCookie(c, session)
		c.Next()
	}
}

const csrfCookieName = "koito_csrf"
const csrfHeaderName = "X-CSRF-Token"

func (a *KoitoAuth) csrfToken(session string) string {
	mac := hmac.New(sha256.New, a.csrfSecret)
	mac.Write([]byte("csrf:"))
	mac.Write([]byte(session))
	return hex.EncodeToString(mac.Sum(nil))
}

func (a *KoitoAuth) setCSRFCookie(c *gin.Context, session string) {
	token := a.csrfToken(session)
	secure := a.secureCookies(c)
	c.SetSameSite(http.SameSiteStrictMode)
	c.SetCookie(csrfCookieName, token, 0, "/", "", secure, false)
}

func (a *KoitoAuth) secureCookies(c *gin.Context) bool {
	if strings.EqualFold(a.config.CookieSecure, "true") {
		return true
	}
	if c.Request.TLS != nil {
		return true
	}
	proto := strings.TrimSpace(strings.Split(c.GetHeader("X-Forwarded-Proto"), ",")[0])
	return strings.EqualFold(proto, "https")
}

// RequireCSRF validates a session-bound double-submit token on state-changing
// requests. Use after KoitoAuth.Middleware, which issues the koito_csrf cookie.
func (a *KoitoAuth) RequireCSRF() gin.HandlerFunc {
	return func(c *gin.Context) {
		if isSafeMethod(c.Request.Method) {
			c.Next()
			return
		}

		session, err := c.Cookie("koito_session")
		cookieToken, cookieErr := c.Cookie(csrfCookieName)
		headerToken := c.GetHeader(csrfHeaderName)
		if err != nil || session == "" || cookieErr != nil || headerToken == "" {
			a.rejectCSRF(c)
			return
		}

		expected := a.csrfToken(session)
		if subtle.ConstantTimeCompare([]byte(cookieToken), []byte(expected)) != 1 ||
			subtle.ConstantTimeCompare([]byte(headerToken), []byte(expected)) != 1 {
			a.rejectCSRF(c)
			return
		}

		c.Next()
	}
}

func (a *KoitoAuth) rejectCSRF(c *gin.Context) {
	slog.Warn("csrf validation failed", "path", c.Request.URL.Path)
	c.AbortWithStatusJSON(http.StatusForbidden, response.ErrorResponse{Error: "invalid_csrf_token"})
}

// RequireSameOrigin rejects state-changing requests whose Origin/Referer does
// not match the request host or configured KOITO_PUBLIC_URL.
func (a *KoitoAuth) RequireSameOrigin() gin.HandlerFunc {
	return func(c *gin.Context) {
		if isSafeMethod(c.Request.Method) {
			c.Next()
			return
		}
		if !a.sameOrigin(c) {
			a.rejectOrigin(c)
			return
		}
		c.Next()
	}
}

// RequireSameOriginForWeb applies same-origin checks to browser-facing Koito
// mutations: any request carrying koito_session, plus the login endpoint.
// API-key/token clients without a session cookie pass through.
func (a *KoitoAuth) RequireSameOriginForWeb() gin.HandlerFunc {
	return func(c *gin.Context) {
		if isSafeMethod(c.Request.Method) {
			c.Next()
			return
		}
		session, err := c.Cookie("koito_session")
		hasSession := err == nil && session != ""
		isLogin := c.Request.URL.Path == "/apis/web/v1/login"
		if !hasSession && !isLogin {
			c.Next()
			return
		}
		if !a.sameOrigin(c) {
			a.rejectOrigin(c)
			return
		}
		c.Next()
	}
}

func (a *KoitoAuth) rejectOrigin(c *gin.Context) {
	slog.Warn("same-origin validation failed", "path", c.Request.URL.Path)
	c.AbortWithStatusJSON(http.StatusForbidden, response.ErrorResponse{Error: "invalid_origin"})
}

func isSafeMethod(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return true
	}
	return false
}

func (a *KoitoAuth) sameOrigin(c *gin.Context) bool {
	source := c.GetHeader("Origin")
	if source == "" {
		source = c.GetHeader("Referer")
	}
	if source == "" {
		return false
	}
	u, err := url.Parse(source)
	if err != nil || u.Host == "" {
		return false
	}
	if strings.EqualFold(u.Host, c.Request.Host) {
		return true
	}
	if a.config.PublicURL != "" {
		if public, err := url.Parse(a.config.PublicURL); err == nil && public.Host != "" && strings.EqualFold(u.Host, public.Host) {
			return true
		}
	}
	return false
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
