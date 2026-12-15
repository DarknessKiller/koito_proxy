package auth_test

import (
	"encoding/hex"
	"net/http"
	"net/http/httptest"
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

var _ = Describe("KoitoAuth CSRF Cookie", func() {
	var (
		rec     *httptest.ResponseRecorder
		cache   *auth.Cache
		cfg     *config.Config
		handler gin.HandlerFunc
	)

	BeforeEach(func() {
		gin.SetMode(gin.TestMode)
		cache = auth.NewCache()
		cfg = &config.Config{UpstreamURL: "http://localhost:9999"}

		handler = auth.NewKoitoAuth(cfg, cache, &http.Client{Timeout: 5 * time.Second}).Middleware()
	})

	doRequest := func(cookie string) *httptest.ResponseRecorder {
		rec = httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(rec)
		req := httptest.NewRequest("POST", "/apis/admin/rules", nil)
		if cookie != "" {
			req.Header.Set("Cookie", cookie)
		}
		ctx.Request = req
		handler(ctx)
		return rec
	}

	It("sets koito_csrf cookie on cache hit", func() {
		cache.Set("koito:valid-session", 5*time.Minute)

		rec = doRequest("koito_session=valid-session")

		cookies := rec.Result().Cookies()
		var csrfCookie *http.Cookie
		for _, c := range cookies {
			if c.Name == "koito_csrf" {
				csrfCookie = c
				break
			}
		}

		Expect(csrfCookie).NotTo(BeNil())
		Expect(csrfCookie.Value).To(HaveLen(64))
		_, err := hex.DecodeString(csrfCookie.Value)
		Expect(err).NotTo(HaveOccurred())
		Expect(csrfCookie.SameSite).To(Equal(http.SameSiteStrictMode))
		Expect(csrfCookie.HttpOnly).To(BeFalse())
		Expect(csrfCookie.Path).To(Equal("/"))
	})

	It("does not set koito_csrf cookie on auth failure", func() {
		rec = doRequest("koito_session=invalid-session")

		cookies := rec.Result().Cookies()
		for _, c := range cookies {
			Expect(c.Name).NotTo(Equal("koito_csrf"))
		}
	})

	It("does not set koito_csrf cookie without session", func() {
		rec = doRequest("")

		cookies := rec.Result().Cookies()
		for _, c := range cookies {
			Expect(c.Name).NotTo(Equal("koito_csrf"))
		}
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
		cache := auth.NewCache()
		cache.Set("koito:"+sessionToken, time.Minute)
		authObj := auth.NewKoitoAuth(&config.Config{UpstreamURL: "http://localhost:9999"}, cache, &http.Client{})
		router = gin.New()
		router.Use(authObj.Middleware(), authObj.RequireCSRF())
		router.Any("/test", func(c *gin.Context) {
			c.Status(http.StatusOK)
		})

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
		Expect(doRequest(http.MethodPost, csrfToken, csrfToken[:63]+"b")).To(Equal(http.StatusForbidden))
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
		authObj := auth.NewKoitoAuth(&config.Config{UpstreamURL: "http://localhost:9999"}, auth.NewCache(), &http.Client{})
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
	It("allows safe methods without Origin", func() {
		Expect(doRequest(http.MethodGet, "", "")).To(Equal(http.StatusOK))
	})

	It("allows configured PublicURL host when request Host differs", func() {
		r := gin.New()
		authObj := auth.NewKoitoAuth(&config.Config{
			UpstreamURL: "http://localhost:9999",
			PublicURL:   "https://music.example.com",
		}, auth.NewCache(), &http.Client{})
		r.Use(authObj.RequireSameOrigin())
		r.Any("/test", func(c *gin.Context) { c.Status(http.StatusOK) })

		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/test", nil)
		req.Header.Set("Origin", "https://music.example.com")
		r.ServeHTTP(rec, req)
		Expect(rec.Code).To(Equal(http.StatusOK))
	})

	It("rejects cookie-less login without Origin", func() {
		r := gin.New()
		authObj := auth.NewKoitoAuth(&config.Config{UpstreamURL: "http://localhost:9999"}, auth.NewCache(), &http.Client{})
		r.Use(authObj.RequireSameOriginForWeb())
		r.Any("/apis/web/v1/login", func(c *gin.Context) { c.Status(http.StatusOK) })

		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "http://proxy.example/apis/web/v1/login", nil)
		r.ServeHTTP(rec, req)
		Expect(rec.Code).To(Equal(http.StatusForbidden))
	})

	It("rejects cookie-carrying mutations without Origin", func() {
		r := gin.New()
		authObj := auth.NewKoitoAuth(&config.Config{UpstreamURL: "http://localhost:9999"}, auth.NewCache(), &http.Client{})
		r.Use(authObj.RequireSameOriginForWeb())
		r.Any("/apis/web/v1/listens", func(c *gin.Context) { c.Status(http.StatusOK) })

		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "http://proxy.example/apis/web/v1/listens", nil)
		req.AddCookie(&http.Cookie{Name: "koito_session", Value: "abc"})
		r.ServeHTTP(rec, req)
		Expect(rec.Code).To(Equal(http.StatusForbidden))
	})

	It("allows cookie-less non-login mutations for token clients", func() {
		r := gin.New()
		authObj := auth.NewKoitoAuth(&config.Config{UpstreamURL: "http://localhost:9999"}, auth.NewCache(), &http.Client{})
		r.Use(authObj.RequireSameOriginForWeb())
		r.Any("/apis/web/v1/listens", func(c *gin.Context) { c.Status(http.StatusOK) })

		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "http://proxy.example/apis/web/v1/listens", nil)
		r.ServeHTTP(rec, req)
		Expect(rec.Code).To(Equal(http.StatusOK))
	})
})

var _ = Describe("Auth cache isolation", func() {
	var (
		cache  *auth.Cache
		cfg    *config.Config
		client *http.Client
	)

	BeforeEach(func() {
		gin.SetMode(gin.TestMode)
		cache = auth.NewCache()
		client = &http.Client{Timeout: time.Second}
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
		}))
		DeferCleanup(upstream.Close)
		cfg = &config.Config{UpstreamURL: upstream.URL}
	})

	It("does not accept a koito cache entry for listenbrainz auth", func() {
		cache.Set("koito:abc", time.Minute)
		r := gin.New()
		r.Use(auth.NewListenBrainzAuth(cfg, cache, client).Middleware())
		r.POST("/test", func(c *gin.Context) { c.Status(http.StatusOK) })

		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/test", nil)
		req.Header.Set("Authorization", "abc")
		r.ServeHTTP(rec, req)
		Expect(rec.Code).To(Equal(http.StatusUnauthorized))
	})

	It("does not accept a listenbrainz cache entry for koito auth", func() {
		cache.Set("lb:abc", time.Minute)
		r := gin.New()
		r.Use(auth.NewKoitoAuth(cfg, cache, client).Middleware())
		r.GET("/test", func(c *gin.Context) { c.Status(http.StatusOK) })

		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/test", nil)
		req.AddCookie(&http.Cookie{Name: "koito_session", Value: "abc"})
		r.ServeHTTP(rec, req)
		Expect(rec.Code).To(Equal(http.StatusUnauthorized))
	})

	It("accepts a namespaced listenbrainz cache entry", func() {
		cache.Set("lb:abc", time.Minute)
		r := gin.New()
		r.Use(auth.NewListenBrainzAuth(cfg, cache, client).Middleware())
		r.POST("/test", func(c *gin.Context) { c.Status(http.StatusOK) })

		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/test", nil)
		req.Header.Set("Authorization", "abc")
		r.ServeHTTP(rec, req)
		Expect(rec.Code).To(Equal(http.StatusOK))
	})
})
