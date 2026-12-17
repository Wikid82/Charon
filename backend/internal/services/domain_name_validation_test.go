package services

import (
	"bytes"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/logger"
	"github.com/styxworks/charon/backend/internal/models"
)

func TestValidateDomainNames_ChecksEveryEntry(t *testing.T) {
	assert.NoError(t, validateDomainNames("good.example.com,*.example.com"))

	// The bad entry is first, then last: every position must be checked.
	err := validateDomainNames("https://bad.example.com,good.example.com")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "https://bad.example.com")

	err = validateDomainNames("good.example.com,bad.example.com/deploy")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "bad.example.com/deploy")
}

func TestProxyHostService_RejectsSchemeOrPathDomainNames(t *testing.T) {
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)

	tests := []struct {
		name        string
		domainNames string
	}{
		{name: "scheme only", domainNames: "https://bad.example.com"},
		{name: "scheme with path", domainNames: "https://smftestsite.example.com/deploy"},
		{name: "path only", domainNames: "bad.example.com/deploy"},
		{name: "scheme in second entry", domainNames: "good.example.com,https://bad.example.com"},
		{name: "path in first entry", domainNames: "bad.example.com/deploy,good.example.com"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			host := &models.ProxyHost{
				UUID:        uuid.New().String(),
				DomainNames: tt.domainNames,
				ForwardHost: "localhost",
				ForwardPort: 8080,
			}
			err := service.Create(host)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "invalid domain name")

			var count int64
			require.NoError(t, db.Model(&models.ProxyHost{}).Count(&count).Error)
			assert.Equal(t, int64(0), count, "a rejected host must not be persisted")
		})
	}
}

func TestRedirectionHostService_RejectsSchemeOrPathDomainNames(t *testing.T) {
	svc := &RedirectionHostService{}

	tests := []struct {
		name        string
		domainNames string
	}{
		{name: "scheme only", domainNames: "https://bad.example.com"},
		{name: "scheme with path", domainNames: "https://smftestsite.example.com/deploy"},
		{name: "path only", domainNames: "bad.example.com/deploy"},
		{name: "scheme in second entry", domainNames: "good.example.com,https://bad.example.com"},
		{name: "path in first entry", domainNames: "bad.example.com/deploy,good.example.com"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			host := &models.RedirectionHost{
				DomainNames: tt.domainNames,
				TargetURL:   "https://new.example.com",
				StatusCode:  301,
			}
			err := svc.validateRedirectionHost(host)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "invalid domain name")
		})
	}

	valid := &models.RedirectionHost{
		DomainNames: "good.example.com,*.example.com",
		TargetURL:   "https://new.example.com",
		StatusCode:  301,
	}
	assert.NoError(t, svc.validateRedirectionHost(valid))
}

func TestWarnInvalidStoredDomainNames_FlagsPreExistingBadRows(t *testing.T) {
	db := setupRedirectionHostTestDB(t)
	proxyRows := []models.ProxyHost{
		{UUID: "ph-bad", DomainNames: "good.example.com,https://smftestsite.example.com/deploy", ForwardHost: "localhost", ForwardPort: 8080},
		{UUID: "ph-clean", DomainNames: "clean.example.com,*.clean.example.com", ForwardHost: "localhost", ForwardPort: 8080},
	}
	require.NoError(t, db.Create(&proxyRows).Error)
	redirRows := []models.RedirectionHost{
		{UUID: "rh-bad", DomainNames: "bad-redirect.example.com/path", TargetURL: "https://new.example.com", StatusCode: 301, Enabled: true},
		{UUID: "rh-clean", DomainNames: "clean-redirect.example.com", TargetURL: "https://new.example.com", StatusCode: 301, Enabled: true},
	}
	require.NoError(t, db.Create(&redirRows).Error)

	var buf bytes.Buffer
	logger.Init(false, &buf)
	t.Cleanup(func() { logger.Init(false, &bytes.Buffer{}) })

	flagged := WarnInvalidStoredDomainNames(db)
	assert.Equal(t, 2, flagged)

	out := buf.String()
	assert.Contains(t, out, "ph-bad", "the warning must identify the proxy host row")
	assert.Contains(t, out, "https://smftestsite.example.com/deploy", "the warning must name the bad value")
	assert.Contains(t, out, "rh-bad", "the warning must identify the redirection host row")
	assert.Contains(t, out, "bad-redirect.example.com/path", "the warning must name the bad value")
	assert.NotContains(t, out, "ph-clean")
	assert.NotContains(t, out, "rh-clean")
	assert.NotContains(t, out, "clean-redirect.example.com")
}

func TestWarnInvalidStoredDomainNames_CleanDataWarnsNothing(t *testing.T) {
	db := setupRedirectionHostTestDB(t)
	require.NoError(t, db.Create(&models.ProxyHost{UUID: "ph-ok", DomainNames: "ok.example.com", ForwardHost: "localhost", ForwardPort: 8080}).Error)

	var buf bytes.Buffer
	logger.Init(false, &buf)
	t.Cleanup(func() { logger.Init(false, &bytes.Buffer{}) })

	assert.Equal(t, 0, WarnInvalidStoredDomainNames(db))
	assert.Empty(t, buf.String())
}

func TestWarnInvalidStoredDomainNames_DBErrorReturnsZero(t *testing.T) {
	db := setupRedirectionHostTestDB(t)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	require.NoError(t, sqlDB.Close())

	assert.Equal(t, 0, WarnInvalidStoredDomainNames(db))
}
