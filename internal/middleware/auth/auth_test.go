package auth_test

import (
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/gin-gonic/gin"

	"koito_proxy/internal/config"
	"koito_proxy/internal/middleware/auth"
)

func TestAuth(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Auth Suite")
}

func newUpstream(status *atomic.Int32) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(int(status.Load()))
	}))
}

var _ = Describe("KoitoAuth Middleware", func() {
	var (
		router   *gin.Engine
		status   atomic.Int32
		upstream *httptest.Server
	)

	BeforeEach(func() {
		gin.SetMode(gin.TestMode)
		status.Store(http.StatusOK)
		upstream = newUpstream(&status)
		DeferCleanup(upstream.Close)

		cfg := &config.Config{UpstreamURL: upstream.URL}
		authObj := auth.NewKoitoAuth(cfg, &http.Client{Timeout: time.Second})
		router = gin.New()
		router.Use(authObj.Middleware())
		router.Any("/test", func(c *gin.Context) { c.Status(http.StatusOK) })
	})

	doRequest := func(cookie string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/test", nil)
		if cookie != "" {
			req.AddCookie(&http.Cookie{Name: "koito_session", Value: cookie})
		}
		router.ServeHTTP(rec, req)
		return rec
	}

	findCSRFCookie := func(rec *httptest.ResponseRecorder) *http.Cookie {
		for _, c := range rec.Result().Cookies() {
			if c.Name == "koito_csrf" {
				return c
			}
		}
		return nil
	}

	It("sets koito_csrf cookie on valid session", func() {
		rec := doRequest("valid-session")
		Expect(rec.Code).To(Equal(http.StatusOK))

		csrfCookie := findCSRFCookie(rec)
		Expect(csrfCookie).NotTo(BeNil())
		Expect(csrfCookie.Value).To(HaveLen(64))
		_, err := hex.DecodeString(csrfCookie.Value)
		Expect(err).NotTo(HaveOccurred())
		Expect(csrfCookie.SameSite).To(Equal(http.SameSiteStrictMode))
		Expect(csrfCookie.HttpOnly).To(BeFalse())
		Expect(csrfCookie.Path).To(Equal("/"))
	})

	It("does not set koito_csrf cookie on auth failure", func() {
		status.Store(http.StatusUnauthorized)
		rec := doRequest("invalid-session")
		Expect(rec.Code).To(Equal(http.StatusUnauthorized))
		Expect(findCSRFCookie(rec)).To(BeNil())
	})

	It("does not set koito_csrf cookie without session", func() {
		rec := doRequest("")
		Expect(rec.Code).To(Equal(http.StatusUnauthorized))
		Expect(findCSRFCookie(rec)).To(BeNil())
	})

	It("revalidates upstream on every request", func() {
		Expect(doRequest("valid-session").Code).To(Equal(http.StatusOK))
		status.Store(http.StatusUnauthorized)
		Expect(doRequest("valid-session").Code).To(Equal(http.StatusUnauthorized))
	})
})

var _ = Describe("KoitoAuth RequireCSRF", func() {
	const sessionToken = "valid-session"

	var (
		router    *gin.Engine
		csrfToken string
	)

	BeforeEach(func() {
		gin.SetMode(gin.TestMode)
		var status atomic.Int32
		status.Store(http.StatusOK)
		upstream := newUpstream(&status)
		DeferCleanup(upstream.Close)

		cfg := &config.Config{UpstreamURL: upstream.URL}
		authObj := auth.NewKoitoAuth(cfg, &http.Client{Timeout: time.Second})
		router = gin.New()
		router.Use(authObj.Middleware(), authObj.RequireCSRF())
		router.Any("/test", func(c *gin.Context) { c.Status(http.StatusOK) })

		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/test", nil)
		req.AddCookie(&http.Cookie{Name: "koito_session", Value: sessionToken})
		router.ServeHTTP(rec, req)
		Expect(rec.Code).To(Equal(http.StatusOK))
		for _, c := range rec.Result().Cookies() {
			if c.Name == "koito_csrf" {
				csrfToken = c.Value
			}
		}
		Expect(csrfToken).To(HaveLen(64))
	})

	doRequest := func(method, cookie, header string) int {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(method, "/test", nil)
		req.AddCookie(&http.Cookie{Name: "koito_session", Value: sessionToken})
		if cookie != "" {
			req.AddCookie(&http.Cookie{Name: "koito_csrf", Value: cookie})
		}
		if header != "" {
			req.Header.Set("X-CSRF-Token", header)
		}
		router.ServeHTTP(rec, req)
		return rec.Code
	}

	It("allows matching cookie and header", func() {
		Expect(doRequest(http.MethodPost, csrfToken, csrfToken)).To(Equal(http.StatusOK))
	})

	It("allows state-changing methods with matching tokens", func() {
		Expect(doRequest(http.MethodPut, csrfToken, csrfToken)).To(Equal(http.StatusOK))
		Expect(doRequest(http.MethodDelete, csrfToken, csrfToken)).To(Equal(http.StatusOK))
		Expect(doRequest(http.MethodPatch, csrfToken, csrfToken)).To(Equal(http.StatusOK))
	})

	It("rejects missing header", func() {
		Expect(doRequest(http.MethodPost, csrfToken, "")).To(Equal(http.StatusForbidden))
	})

	It("rejects missing cookie", func() {
		Expect(doRequest(http.MethodPost, "", csrfToken)).To(Equal(http.StatusForbidden))
	})

	It("rejects mismatched tokens", func() {
		tampered := csrfToken[:63] + "0"
		if tampered == csrfToken {
			tampered = csrfToken[:63] + "1"
		}
		Expect(doRequest(http.MethodPost, csrfToken, tampered)).To(Equal(http.StatusForbidden))
	})

	It("rejects a planted token even when header matches cookie", func() {
		planted := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		Expect(doRequest(http.MethodPost, planted, planted)).To(Equal(http.StatusForbidden))
	})

	It("allows safe methods without tokens", func() {
		Expect(doRequest(http.MethodGet, "", "")).To(Equal(http.StatusOK))
		Expect(doRequest(http.MethodHead, "", "")).To(Equal(http.StatusOK))
		Expect(doRequest(http.MethodOptions, "", "")).To(Equal(http.StatusOK))
	})
})

var _ = Describe("KoitoAuth RequireSameOrigin", func() {
	var router *gin.Engine

	BeforeEach(func() {
		gin.SetMode(gin.TestMode)
		router = gin.New()
		authObj := auth.NewKoitoAuth(&config.Config{UpstreamURL: "http://localhost:9999"}, &http.Client{})
		router.Use(authObj.RequireSameOrigin())
		router.Any("/test", func(c *gin.Context) {
			c.Status(http.StatusOK)
		})
	})

	doRequest := func(method, origin, referer string) int {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(method, "http://proxy.example/test", nil)
		req.Host = "proxy.example"
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		if referer != "" {
			req.Header.Set("Referer", referer)
		}
		router.ServeHTTP(rec, req)
		return rec.Code
	}

	It("allows matching Origin", func() {
		Expect(doRequest(http.MethodPost, "http://proxy.example", "")).To(Equal(http.StatusOK))
	})

	It("allows matching Referer", func() {
		Expect(doRequest(http.MethodPost, "", "http://proxy.example/album/1")).To(Equal(http.StatusOK))
	})

	It("rejects cross-site Origin", func() {
		Expect(doRequest(http.MethodPost, "http://evil.example", "")).To(Equal(http.StatusForbidden))
	})

	It("ignores cross-site Referer when Origin matches", func() {
		Expect(doRequest(http.MethodPost, "http://proxy.example", "http://evil.example/x")).To(Equal(http.StatusOK))
	})

	It("rejects missing Origin and Referer", func() {
		Expect(doRequest(http.MethodPost, "", "")).To(Equal(http.StatusForbidden))
	})

	It("allows safe methods without Origin", func() {
		Expect(doRequest(http.MethodGet, "", "")).To(Equal(http.StatusOK))
	})

	It("allows configured PublicURL host when request Host differs", func() {
		r := gin.New()
		authObj := auth.NewKoitoAuth(&config.Config{
			UpstreamURL: "http://localhost:9999",
			PublicURL:   "https://music.example.com",
		}, &http.Client{})
		r.Use(authObj.RequireSameOrigin())
		r.Any("/test", func(c *gin.Context) { c.Status(http.StatusOK) })

		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/test", nil)
		req.Header.Set("Origin", "https://music.example.com")
		r.ServeHTTP(rec, req)
		Expect(rec.Code).To(Equal(http.StatusOK))
	})
})

var _ = Describe("KoitoAuth RequireSameOriginForWeb", func() {
	var router *gin.Engine

	BeforeEach(func() {
		gin.SetMode(gin.TestMode)
		authObj := auth.NewKoitoAuth(&config.Config{UpstreamURL: "http://localhost:9999"}, &http.Client{})
		router = gin.New()
		router.Use(authObj.RequireSameOriginForWeb())
		router.Any("/*path", func(c *gin.Context) { c.Status(http.StatusOK) })
	})

	doRequest := func(path, origin string, withCookie bool) int {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "http://proxy.example"+path, nil)
		if withCookie {
			req.AddCookie(&http.Cookie{Name: "koito_session", Value: "abc"})
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		router.ServeHTTP(rec, req)
		return rec.Code
	}

	It("rejects cookie-less login without Origin", func() {
		Expect(doRequest("/apis/web/v1/login", "", false)).To(Equal(http.StatusForbidden))
	})

	It("rejects cookie-carrying mutations without Origin", func() {
		Expect(doRequest("/apis/web/v1/listens", "", true)).To(Equal(http.StatusForbidden))
	})

	It("allows cookie-less non-login mutations for token clients", func() {
		Expect(doRequest("/apis/web/v1/listens", "", false)).To(Equal(http.StatusOK))
	})

	It("allows same-origin browser mutations", func() {
		Expect(doRequest("/apis/web/v1/listens", "http://proxy.example", true)).To(Equal(http.StatusOK))
		Expect(doRequest("/apis/web/v1/login", "http://proxy.example", false)).To(Equal(http.StatusOK))
	})
})

var _ = Describe("ListenBrainzAuth Middleware", func() {
	var (
		router   *gin.Engine
		status   atomic.Int32
		upstream *httptest.Server
	)

	BeforeEach(func() {
		gin.SetMode(gin.TestMode)
		status.Store(http.StatusOK)
		upstream = newUpstream(&status)
		DeferCleanup(upstream.Close)

		cfg := &config.Config{UpstreamURL: upstream.URL}
		authObj := auth.NewListenBrainzAuth(cfg, &http.Client{Timeout: time.Second})
		router = gin.New()
		router.Use(authObj.Middleware())
		router.POST("/test", func(c *gin.Context) { c.Status(http.StatusOK) })
	})

	It("accepts a valid Authorization token", func() {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/test", nil)
		req.Header.Set("Authorization", "Bearer abc")
		router.ServeHTTP(rec, req)
		Expect(rec.Code).To(Equal(http.StatusOK))
	})

	It("rejects a revoked token without caching it", func() {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/test", nil)
		req.Header.Set("Authorization", "Bearer abc")
		router.ServeHTTP(rec, req)
		Expect(rec.Code).To(Equal(http.StatusOK))

		status.Store(http.StatusUnauthorized)
		rec = httptest.NewRecorder()
		req = httptest.NewRequest(http.MethodPost, "/test", nil)
		req.Header.Set("Authorization", "Bearer abc")
		router.ServeHTTP(rec, req)
		Expect(rec.Code).To(Equal(http.StatusUnauthorized))
	})
})
