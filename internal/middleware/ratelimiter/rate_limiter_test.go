package ratelimiter_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/gin-gonic/gin"

	"koito_proxy/internal/config"
	"koito_proxy/internal/middleware/ratelimiter"
)

const (
	enabled  = "true"
	disabled = "false"

	defaultRPS   = "10"
	defaultBurst = "5"

	singleTokenRPS   = "1"
	singleTokenBurst = "1"

	invalidRPS   = "0"
	invalidBurst = "0"

	testPath = "/test"
	testIP   = "127.0.0.1"
)

func TestRateLimiter(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "RateLimiter Suite")
}

func newConfig(rateLimitEnabled, rps, burst string) *config.Config {
	return &config.Config{
		RateLimitEnabled:  rateLimitEnabled,
		RequestsPerSecond: rps,
		Burst:             burst,
	}
}

var _ = Describe("RateLimitMiddleware", func() {
	var (
		router *gin.Engine
		rec    *httptest.ResponseRecorder
	)

	BeforeEach(func() {
		gin.SetMode(gin.TestMode)
		rec = httptest.NewRecorder()
	})

	setupRouter := func(cfg *config.Config) {
		router = gin.New()
		router.Use(ratelimiter.RateLimitMiddleware(cfg))
		router.Any("/*path", func(c *gin.Context) {
			c.JSON(http.StatusOK, gin.H{"ok": true})
		})
	}

	doRequest := func(method, path string) {
		req := httptest.NewRequest(method, path, nil)
		router.ServeHTTP(rec, req)
	}

	Describe("rate limiting enabled", func() {
		Context("with sufficient burst capacity", func() {
			BeforeEach(func() {
				setupRouter(newConfig(enabled, defaultRPS, defaultBurst))
			})

			It("allows requests within the limit", func() {
				doRequest(http.MethodGet, testPath)
				Expect(rec.Code).To(Equal(http.StatusOK))
			})
		})

		Context("with exhausted burst", func() {
			BeforeEach(func() {
				setupRouter(newConfig(enabled, singleTokenRPS, singleTokenBurst))
			})

			It("rejects requests exceeding the limit with 429", func() {
				doRequest(http.MethodGet, testPath)
				Expect(rec.Code).To(Equal(http.StatusOK))

				rec = httptest.NewRecorder()
				doRequest(http.MethodGet, testPath)
				Expect(rec.Code).To(Equal(http.StatusTooManyRequests))
			})
		})
	})

	Describe("rate limiting disabled", func() {
		BeforeEach(func() {
			setupRouter(newConfig(disabled, defaultRPS, defaultBurst))
		})

		It("allows all requests", func() {
			doRequest(http.MethodGet, testPath)
			Expect(rec.Code).To(Equal(http.StatusOK))

			rec = httptest.NewRecorder()
			doRequest(http.MethodGet, testPath)
			Expect(rec.Code).To(Equal(http.StatusOK))
		})
	})

	Describe("token bucket", func() {
		It("allows requests up to capacity", func() {
			tb := ratelimiter.NewTokenBucket(3, 10)
			Expect(tb.Allow(testIP)).To(BeTrue())
			Expect(tb.Allow(testIP)).To(BeTrue())
			Expect(tb.Allow(testIP)).To(BeTrue())
			Expect(tb.Allow(testIP)).To(BeFalse())
		})

		It("rejects when capacity is exhausted", func() {
			tb := ratelimiter.NewTokenBucket(1, 0)
			Expect(tb.Allow(testIP)).To(BeTrue())
			Expect(tb.Allow(testIP)).To(BeFalse())
		})
	})

	Describe("GlobalLimiterFactory", func() {
		It("returns error when disabled", func() {
			_, err := ratelimiter.GlobalLimiterFactory(newConfig(disabled, defaultRPS, defaultBurst))
			Expect(err).To(HaveOccurred())
		})

		It("returns error for invalid config", func() {
			_, err := ratelimiter.GlobalLimiterFactory(newConfig(enabled, invalidRPS, invalidBurst))
			Expect(err).To(HaveOccurred())
		})

		It("creates limiter with valid config", func() {
			limiter, err := ratelimiter.GlobalLimiterFactory(newConfig(enabled, defaultRPS, defaultBurst))
			Expect(err).NotTo(HaveOccurred())
			Expect(limiter).NotTo(BeNil())
		})
	})
})

var _ = Describe("PerIPLimiter", func() {
	It("gives each client IP an independent bucket", func() {
		limiter, err := ratelimiter.GlobalLimiterFactory(newConfig(enabled, singleTokenRPS, singleTokenBurst))
		Expect(err).NotTo(HaveOccurred())

		Expect(limiter.Allow("1.1.1.1")).To(BeTrue())
		Expect(limiter.Allow("1.1.1.1")).To(BeFalse())
		Expect(limiter.Allow("2.2.2.2")).To(BeTrue())
	})

	It("does not let one exhausted client block another via middleware", func() {
		router := gin.New()
		router.Use(ratelimiter.RateLimitMiddleware(newConfig(enabled, singleTokenRPS, singleTokenBurst)))
		router.Any("/*path", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"ok": true}) })

		send := func(remoteAddr string) int {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, testPath, nil)
			req.RemoteAddr = remoteAddr
			router.ServeHTTP(rec, req)
			return rec.Code
		}

		Expect(send("1.1.1.1:1000")).To(Equal(http.StatusOK))
		Expect(send("1.1.1.1:1001")).To(Equal(http.StatusTooManyRequests))
		Expect(send("2.2.2.2:1000")).To(Equal(http.StatusOK))
	})
	It("caps the bucket map under an IP flood", func() {
		limiter, err := ratelimiter.GlobalLimiterFactory(newConfig(enabled, singleTokenRPS, singleTokenBurst))
		Expect(err).NotTo(HaveOccurred())

		for i := 0; i < 10050; i++ {
			limiter.Allow(fmt.Sprintf("10.%d.%d.%d", (i>>16)&255, (i>>8)&255, i&255))
		}
		Expect(limiter.Allow("203.0.113.1")).To(BeTrue())
	})
})
