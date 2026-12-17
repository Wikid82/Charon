package handlers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/styxworks/hermes/transport"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/services"
	"github.com/styxworks/charon/backend/internal/testutil"
)

// TestDomainCreate_NotificationSendOutlivesRequest checks that a notification started by a request is
// still delivered after the request has ended and its context was cancelled.
func TestDomainCreate_NotificationSendOutlivesRequest(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(testutil.LegacyMemoryDSN(t)), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&models.Domain{}, &models.Notification{}, &models.NotificationProvider{}))
	require.NoError(t, db.Create(&models.NotificationProvider{
		ID:            "domain-notify",
		Name:          "Ops Discord",
		Type:          "discord",
		URL:           "https://discord.com/api/webhooks/123456789/request-scoped-token",
		Template:      "minimal",
		Enabled:       true,
		NotifyDomains: true,
	}).Error)

	// The destination answers only after the test has ended the request.
	release := make(chan struct{})
	delivered := make(chan error, 1)
	rt := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		<-release
		delivered <- req.Context().Err()
		return &http.Response{StatusCode: http.StatusCreated, Body: http.NoBody, Header: make(http.Header)}, nil
	})
	wrapper := transport.NewWrapper(
		transport.WithURLValidator(func(rawURL string, _ bool) (string, error) { return rawURL, nil }),
		transport.WithClientFactory(func(bool, int) *http.Client { return &http.Client{Transport: rt} }),
		transport.WithRetryPolicy(transport.RetryPolicy{MaxAttempts: 1}),
	)
	ns := services.NewNotificationService(db, nil, services.WithNotifyTransportWrapper(wrapper))

	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.POST("/api/v1/domains", NewDomainHandler(db, ns).Create)

	reqCtx, endRequest := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodPost, "/api/v1/domains", strings.NewReader(`{"name":"notify.example.com"}`))
	req.Header.Set("Content-Type", "application/json")
	req = req.WithContext(reqCtx)
	resp := httptest.NewRecorder()
	router.ServeHTTP(resp, req)
	require.Equal(t, http.StatusCreated, resp.Code)

	endRequest()
	close(release)

	select {
	case err := <-delivered:
		require.NoError(t, err, "the send must not see the request's cancellation")
	case <-time.After(5 * time.Second):
		t.Fatal("notification was never delivered")
	}
}

// roundTripFunc adapts a function to http.RoundTripper for handler-level transport fakes.
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }
