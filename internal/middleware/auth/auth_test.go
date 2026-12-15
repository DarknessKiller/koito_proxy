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
		cache.Set("valid-session", 15*time.Minute)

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
	const token = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

	var router *gin.Engine

	BeforeEach(func() {
		gin.SetMode(gin.TestMode)
		router = gin.New()
		authObj := auth.NewKoitoAuth(&config.Config{UpstreamURL: "http://localhost:9999"}, auth.NewCache(), &http.Client{})
		router.Use(authObj.RequireCSRF())
		router.Any("/test", func(c *gin.Context) {
			c.Status(http.StatusOK)
		})
	})

	doRequest := func(method, cookie, header string) int {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(method, "/test", nil)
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
		Expect(doRequest(http.MethodPost, token, token)).To(Equal(http.StatusOK))
	})

	It("allows state-changing methods with matching tokens", func() {
		Expect(doRequest(http.MethodPut, token, token)).To(Equal(http.StatusOK))
		Expect(doRequest(http.MethodDelete, token, token)).To(Equal(http.StatusOK))
		Expect(doRequest(http.MethodPatch, token, token)).To(Equal(http.StatusOK))
	})

	It("rejects missing header", func() {
		Expect(doRequest(http.MethodPost, token, "")).To(Equal(http.StatusForbidden))
	})

	It("rejects missing cookie", func() {
		Expect(doRequest(http.MethodPost, "", token)).To(Equal(http.StatusForbidden))
	})

	It("rejects mismatched tokens", func() {
		other := token[:63] + "b"
		Expect(doRequest(http.MethodPost, token, other)).To(Equal(http.StatusForbidden))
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
})
