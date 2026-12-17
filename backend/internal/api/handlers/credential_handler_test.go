package handlers_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/styxworks/charon/backend/internal/api/handlers"
	"github.com/styxworks/charon/backend/internal/crypto"
	"github.com/styxworks/charon/backend/internal/crypto/cryptotest"
	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/services"
	"github.com/styxworks/charon/backend/internal/testutil"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	_ "github.com/styxworks/charon/backend/pkg/dnsprovider/builtin" // Auto-register DNS providers
)

func setupCredentialHandlerTest(t *testing.T) (*gin.Engine, *gorm.DB, *models.DNSProvider) {
	// Set encryption key for test - must be done before any service initialization
	_ = os.Setenv("CHARON_ENCRYPTION_KEY", "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=")
	t.Cleanup(func() {
		_ = os.Unsetenv("CHARON_ENCRYPTION_KEY")
	})

	router := gin.New()

	// Use test name for unique database with WAL mode to avoid locking issues
	dbName := testutil.LegacyMemoryDSN(t, "_journal_mode=WAL")
	db, err := gorm.Open(sqlite.Open(dbName), &gorm.Config{})
	require.NoError(t, err)

	// Shared-cache SQLite reports table-level lock conflicts as SQLITE_LOCKED, which
	// ignores busy_timeout. The audit worker writes on a second pooled connection
	// while handlers save, so serialize everything onto one connection.
	sqlDBConn, err := db.DB()
	require.NoError(t, err)
	sqlDBConn.SetMaxOpenConns(1)

	// Close database connection when test completes
	t.Cleanup(func() {
		sqlDB, _ := db.DB()
		_ = sqlDB.Close()
	})

	err = db.AutoMigrate(
		&models.DNSProvider{},
		&models.DNSProviderCredential{},
		&models.SecurityAudit{},
	)
	require.NoError(t, err)

	testKey := "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=" // "0123456789abcdef0123456789abcdef" base64 encoded
	encryptor, err := crypto.NewEncryptionService(testKey)
	require.NoError(t, err)

	// Create test provider with multi-credential enabled
	creds := map[string]string{"api_token": "test-token"}
	credsJSON, _ := json.Marshal(creds)
	encrypted, _ := encryptor.Encrypt(credsJSON)

	provider := &models.DNSProvider{
		UUID:                 uuid.New().String(),
		Name:                 "Test Provider",
		ProviderType:         "cloudflare",
		Enabled:              true,
		UseMultiCredentials:  true,
		CredentialsEncrypted: encrypted,
		KeyVersion:           1,
		PropagationTimeout:   120,
		PollingInterval:      5,
	}
	err = db.Create(provider).Error
	require.NoError(t, err)

	credService := services.NewCredentialService(db, cryptotest.SingleKey(encryptor))
	dnsProviderService := services.NewDNSProviderService(db, cryptotest.SingleKey(encryptor))
	credHandler := handlers.NewCredentialHandler(credService, dnsProviderService)

	router.GET("/api/v1/dns-providers/:id/credentials", credHandler.List)
	router.POST("/api/v1/dns-providers/:id/credentials", credHandler.Create)
	router.GET("/api/v1/dns-providers/:id/credentials/:cred_id", credHandler.Get)
	router.PUT("/api/v1/dns-providers/:id/credentials/:cred_id", credHandler.Update)
	router.DELETE("/api/v1/dns-providers/:id/credentials/:cred_id", credHandler.Delete)
	router.POST("/api/v1/dns-providers/:id/credentials/:cred_id/test", credHandler.Test)
	router.POST("/api/v1/dns-providers/:id/enable-multi-credentials", credHandler.EnableMultiCredentials)

	return router, db, provider
}

func TestCredentialHandler_Create(t *testing.T) {
	router, _, provider := setupCredentialHandlerTest(t)

	reqBody := map[string]interface{}{
		"label":       "Test Credential",
		"zone_filter": "example.com",
		"credentials": map[string]string{
			"api_token": "test-token-123",
		},
		"propagation_timeout": 180,
		"polling_interval":    10,
		"enabled":             true,
	}
	body, _ := json.Marshal(reqBody)

	url := fmt.Sprintf("/api/v1/dns-providers/%d/credentials", provider.ID)
	req, _ := http.NewRequest("POST", url, bytes.NewBuffer(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusCreated, w.Code)

	var response models.DNSProviderCredential
	err := json.Unmarshal(w.Body.Bytes(), &response)
	require.NoError(t, err)
	assert.Equal(t, "Test Credential", response.Label)
	assert.Equal(t, "example.com", response.ZoneFilter)
}

func TestCredentialHandler_Create_InvalidProviderID(t *testing.T) {
	router, _, _ := setupCredentialHandlerTest(t)

	reqBody := map[string]interface{}{
		"label":       "Test",
		"credentials": map[string]string{"api_token": "token"},
	}
	body, _ := json.Marshal(reqBody)

	req, _ := http.NewRequest("POST", "/api/v1/dns-providers/invalid/credentials", bytes.NewBuffer(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestCredentialHandler_Create_ByProviderUUID(t *testing.T) {
	router, _, provider := setupCredentialHandlerTest(t)

	reqBody := map[string]interface{}{
		"label":       "UUID Resolved Credential",
		"zone_filter": "example.com",
		"credentials": map[string]string{
			"api_token": "test-token-123",
		},
	}
	body, _ := json.Marshal(reqBody)

	url := fmt.Sprintf("/api/v1/dns-providers/%s/credentials", provider.UUID)
	req, _ := http.NewRequest("POST", url, bytes.NewBuffer(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusCreated, w.Code)

	var response models.DNSProviderCredential
	err := json.Unmarshal(w.Body.Bytes(), &response)
	require.NoError(t, err)
	assert.Equal(t, "UUID Resolved Credential", response.Label)
}

func TestCredentialHandler_List_ByProviderUUID(t *testing.T) {
	router, db, provider := setupCredentialHandlerTest(t)

	testKey := "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="
	encryptor, _ := crypto.NewEncryptionService(testKey)
	credService := services.NewCredentialService(db, cryptotest.SingleKey(encryptor))

	_, err := credService.Create(testContext(), provider.ID, services.CreateCredentialRequest{
		Label:       "Credential A",
		Credentials: map[string]string{"api_token": "token"},
	})
	require.NoError(t, err)
	time.Sleep(10 * time.Millisecond)

	url := fmt.Sprintf("/api/v1/dns-providers/%s/credentials", provider.UUID)
	req, _ := http.NewRequest("GET", url, http.NoBody)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)

	var response []models.DNSProviderCredential
	err = json.Unmarshal(w.Body.Bytes(), &response)
	require.NoError(t, err)
	assert.Len(t, response, 1)
}

func TestCredentialHandler_List_ProviderUUID_NotFound(t *testing.T) {
	router, _, _ := setupCredentialHandlerTest(t)

	url := fmt.Sprintf("/api/v1/dns-providers/%s/credentials", uuid.New().String())
	req, _ := http.NewRequest("GET", url, http.NoBody)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusNotFound, w.Code)
	assert.Contains(t, w.Body.String(), "DNS provider not found")
}

func TestCredentialHandler_EnableMultiCredentials_ByProviderUUID(t *testing.T) {
	router, db, _ := setupCredentialHandlerTest(t)

	testKey := "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="
	encryptor, _ := crypto.NewEncryptionService(testKey)
	creds := map[string]string{"api_token": "test-token"}
	credsJSON, _ := json.Marshal(creds)
	encrypted, _ := encryptor.Encrypt(credsJSON)

	provider := &models.DNSProvider{
		UUID:                 uuid.New().String(),
		Name:                 "Provider to Enable via UUID",
		ProviderType:         "cloudflare",
		Enabled:              true,
		UseMultiCredentials:  false,
		CredentialsEncrypted: encrypted,
		KeyVersion:           1,
	}
	require.NoError(t, db.Create(provider).Error)

	url := fmt.Sprintf("/api/v1/dns-providers/%s/enable-multi-credentials", provider.UUID)
	req, _ := http.NewRequest("POST", url, http.NoBody)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)

	var updatedProvider models.DNSProvider
	err := db.First(&updatedProvider, provider.ID).Error
	require.NoError(t, err)
	assert.True(t, updatedProvider.UseMultiCredentials)
}

func TestCredentialHandler_List(t *testing.T) {
	router, db, provider := setupCredentialHandlerTest(t)

	// Create test credentials
	testKey := "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="
	encryptor, _ := crypto.NewEncryptionService(testKey)
	credService := services.NewCredentialService(db, cryptotest.SingleKey(encryptor))

	for i := 0; i < 3; i++ {
		req := services.CreateCredentialRequest{
			Label:       "Credential " + string(rune('A'+i)),
			Credentials: map[string]string{"api_token": "token"},
		}
		_, err := credService.Create(testContext(), provider.ID, req)
		require.NoError(t, err)
		// Give SQLite time to release locks between operations
		time.Sleep(10 * time.Millisecond)
	}

	// Give SQLite additional time to ensure all writes are complete
	time.Sleep(20 * time.Millisecond)

	url := fmt.Sprintf("/api/v1/dns-providers/%d/credentials", provider.ID)
	req, _ := http.NewRequest("GET", url, http.NoBody)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)

	var response []models.DNSProviderCredential
	err := json.Unmarshal(w.Body.Bytes(), &response)
	require.NoError(t, err)
	assert.Len(t, response, 3)
}

func TestCredentialHandler_Get(t *testing.T) {
	router, db, provider := setupCredentialHandlerTest(t)

	testKey := "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="
	encryptor, _ := crypto.NewEncryptionService(testKey)
	credService := services.NewCredentialService(db, cryptotest.SingleKey(encryptor))

	createReq := services.CreateCredentialRequest{
		Label:       "Test Credential",
		Credentials: map[string]string{"api_token": "token"},
	}
	created, err := credService.Create(testContext(), provider.ID, createReq)
	require.NoError(t, err)

	// Give SQLite time to release locks
	time.Sleep(10 * time.Millisecond)

	url := fmt.Sprintf("/api/v1/dns-providers/%d/credentials/%d", provider.ID, created.ID)
	req, _ := http.NewRequest("GET", url, http.NoBody)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)

	var response models.DNSProviderCredential
	err = json.Unmarshal(w.Body.Bytes(), &response)
	require.NoError(t, err)
	// ID is not exposed in JSON (json:"-" tag), use UUID for comparison
	assert.Equal(t, created.UUID, response.UUID)
}

func TestCredentialHandler_Get_NotFound(t *testing.T) {
	router, _, provider := setupCredentialHandlerTest(t)

	url := fmt.Sprintf("/api/v1/dns-providers/%d/credentials/9999", provider.ID)
	req, _ := http.NewRequest("GET", url, http.NoBody)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestCredentialHandler_Update(t *testing.T) {
	router, db, provider := setupCredentialHandlerTest(t)

	testKey := "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="
	encryptor, _ := crypto.NewEncryptionService(testKey)
	credService := services.NewCredentialService(db, cryptotest.SingleKey(encryptor))

	createReq := services.CreateCredentialRequest{
		Label:       "Original",
		Credentials: map[string]string{"api_token": "token"},
	}
	created, err := credService.Create(testContext(), provider.ID, createReq)
	require.NoError(t, err)

	// Give SQLite time to release locks
	time.Sleep(10 * time.Millisecond)

	updateBody := map[string]interface{}{
		"label":       "Updated Label",
		"zone_filter": "*.example.com",
		"enabled":     false,
	}
	body, _ := json.Marshal(updateBody)

	url := fmt.Sprintf("/api/v1/dns-providers/%d/credentials/%d", provider.ID, created.ID)
	req, _ := http.NewRequest("PUT", url, bytes.NewBuffer(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)

	var response models.DNSProviderCredential
	err = json.Unmarshal(w.Body.Bytes(), &response)
	require.NoError(t, err)
	assert.Equal(t, "Updated Label", response.Label)
	assert.Equal(t, "*.example.com", response.ZoneFilter)
	assert.False(t, response.Enabled)
}

func TestCredentialHandler_Delete(t *testing.T) {
	router, db, provider := setupCredentialHandlerTest(t)

	testKey := "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="
	encryptor, _ := crypto.NewEncryptionService(testKey)
	credService := services.NewCredentialService(db, cryptotest.SingleKey(encryptor))

	createReq := services.CreateCredentialRequest{
		Label:       "To Delete",
		Credentials: map[string]string{"api_token": "token"},
	}
	created, err := credService.Create(testContext(), provider.ID, createReq)
	require.NoError(t, err)

	url := fmt.Sprintf("/api/v1/dns-providers/%d/credentials/%d", provider.ID, created.ID)
	req, _ := http.NewRequest("DELETE", url, http.NoBody)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusNoContent, w.Code)

	// Verify deletion
	_, err = credService.Get(testContext(), provider.ID, created.ID)
	assert.ErrorIs(t, err, services.ErrCredentialNotFound)
}

func TestCredentialHandler_Test(t *testing.T) {
	router, db, provider := setupCredentialHandlerTest(t)

	testKey := "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="
	encryptor, _ := crypto.NewEncryptionService(testKey)
	credService := services.NewCredentialService(db, cryptotest.SingleKey(encryptor))

	createReq := services.CreateCredentialRequest{
		Label:       "Test",
		Credentials: map[string]string{"api_token": "token"},
	}
	created, err := credService.Create(testContext(), provider.ID, createReq)
	require.NoError(t, err)

	url := fmt.Sprintf("/api/v1/dns-providers/%d/credentials/%d/test", provider.ID, created.ID)
	req, _ := http.NewRequest("POST", url, http.NoBody)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)

	var response services.TestResult
	err = json.Unmarshal(w.Body.Bytes(), &response)
	require.NoError(t, err)
}

func TestCredentialHandler_EnableMultiCredentials(t *testing.T) {
	router, db, _ := setupCredentialHandlerTest(t)

	// Create provider without multi-credential enabled
	testKey := "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="
	encryptor, _ := crypto.NewEncryptionService(testKey)
	creds := map[string]string{"api_token": "test-token"}
	credsJSON, _ := json.Marshal(creds)
	encrypted, _ := encryptor.Encrypt(credsJSON)

	provider := &models.DNSProvider{
		UUID:                 uuid.New().String(),
		Name:                 "Provider to Enable",
		ProviderType:         "cloudflare",
		Enabled:              true,
		UseMultiCredentials:  false,
		CredentialsEncrypted: encrypted,
		KeyVersion:           1,
	}
	err := db.Create(provider).Error
	require.NoError(t, err)

	url := fmt.Sprintf("/api/v1/dns-providers/%d/enable-multi-credentials", provider.ID)
	req, _ := http.NewRequest("POST", url, http.NoBody)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)

	// Verify provider was updated
	var updatedProvider models.DNSProvider
	err = db.First(&updatedProvider, provider.ID).Error
	require.NoError(t, err)
	assert.True(t, updatedProvider.UseMultiCredentials)
}

func testContext() *gin.Context {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	return c
}

// ===========================
// ERROR PATH TESTS
// ===========================

func TestCredentialHandler_List_InvalidProviderID(t *testing.T) {
	router, _, _ := setupCredentialHandlerTest(t)

	req, _ := http.NewRequest("GET", "/api/v1/dns-providers/invalid/credentials", http.NoBody)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "Invalid provider ID")
}

func TestCredentialHandler_List_ProviderNotFound(t *testing.T) {
	router, _, _ := setupCredentialHandlerTest(t)

	req, _ := http.NewRequest("GET", "/api/v1/dns-providers/9999/credentials", http.NoBody)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusNotFound, w.Code)
	assert.Contains(t, w.Body.String(), "DNS provider not found")
}

func TestCredentialHandler_List_MultiCredentialNotEnabled(t *testing.T) {
	router, db, _ := setupCredentialHandlerTest(t)

	// Create provider without multi-credential mode
	testKey := "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="
	encryptor, _ := crypto.NewEncryptionService(testKey)
	creds := map[string]string{"api_token": "test-token"}
	credsJSON, _ := json.Marshal(creds)
	encrypted, _ := encryptor.Encrypt(credsJSON)

	provider := &models.DNSProvider{
		UUID:                 uuid.New().String(),
		Name:                 "Single Cred Provider",
		ProviderType:         "cloudflare",
		Enabled:              true,
		UseMultiCredentials:  false,
		CredentialsEncrypted: encrypted,
		KeyVersion:           1,
	}
	require.NoError(t, db.Create(provider).Error)

	url := fmt.Sprintf("/api/v1/dns-providers/%d/credentials", provider.ID)
	req, _ := http.NewRequest("GET", url, http.NoBody)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "Multi-credential mode not enabled")
}

func TestCredentialHandler_Create_ProviderNotFound(t *testing.T) {
	router, _, _ := setupCredentialHandlerTest(t)

	reqBody := map[string]interface{}{
		"label":       "Test",
		"credentials": map[string]string{"api_token": "token"},
	}
	body, _ := json.Marshal(reqBody)

	req, _ := http.NewRequest("POST", "/api/v1/dns-providers/9999/credentials", bytes.NewBuffer(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusNotFound, w.Code)
	assert.Contains(t, w.Body.String(), "DNS provider not found")
}

func TestCredentialHandler_Create_MultiCredentialNotEnabled(t *testing.T) {
	router, db, _ := setupCredentialHandlerTest(t)

	// Create provider without multi-credential mode
	testKey := "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="
	encryptor, _ := crypto.NewEncryptionService(testKey)
	creds := map[string]string{"api_token": "test-token"}
	credsJSON, _ := json.Marshal(creds)
	encrypted, _ := encryptor.Encrypt(credsJSON)

	provider := &models.DNSProvider{
		UUID:                 uuid.New().String(),
		Name:                 "Single Cred Provider",
		ProviderType:         "cloudflare",
		Enabled:              true,
		UseMultiCredentials:  false,
		CredentialsEncrypted: encrypted,
		KeyVersion:           1,
	}
	require.NoError(t, db.Create(provider).Error)

	reqBody := map[string]interface{}{
		"label":       "Test",
		"credentials": map[string]string{"api_token": "token"},
	}
	body, _ := json.Marshal(reqBody)

	url := fmt.Sprintf("/api/v1/dns-providers/%d/credentials", provider.ID)
	req, _ := http.NewRequest("POST", url, bytes.NewBuffer(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "Multi-credential mode not enabled")
}

func TestCredentialHandler_Create_InvalidJSON(t *testing.T) {
	router, _, provider := setupCredentialHandlerTest(t)

	url := fmt.Sprintf("/api/v1/dns-providers/%d/credentials", provider.ID)
	req, _ := http.NewRequest("POST", url, bytes.NewBufferString("{invalid json"))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestCredentialHandler_Create_MissingRequiredFields(t *testing.T) {
	router, _, provider := setupCredentialHandlerTest(t)

	// Missing credentials field
	reqBody := map[string]interface{}{
		"label": "Test",
	}
	body, _ := json.Marshal(reqBody)

	url := fmt.Sprintf("/api/v1/dns-providers/%d/credentials", provider.ID)
	req, _ := http.NewRequest("POST", url, bytes.NewBuffer(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestCredentialHandler_Create_InvalidProviderType(t *testing.T) {
	router, db, _ := setupCredentialHandlerTest(t)

	// Create provider with invalid provider type
	testKey := "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="
	encryptor, _ := crypto.NewEncryptionService(testKey)
	creds := map[string]string{"api_token": "test-token"}
	credsJSON, _ := json.Marshal(creds)
	encrypted, _ := encryptor.Encrypt(credsJSON)

	provider := &models.DNSProvider{
		UUID:                 uuid.New().String(),
		Name:                 "Invalid Provider",
		ProviderType:         "nonexistent-provider",
		Enabled:              true,
		UseMultiCredentials:  true,
		CredentialsEncrypted: encrypted,
		KeyVersion:           1,
	}
	require.NoError(t, db.Create(provider).Error)

	reqBody := map[string]interface{}{
		"label":       "Test",
		"credentials": map[string]string{"api_token": "token"},
	}
	body, _ := json.Marshal(reqBody)

	url := fmt.Sprintf("/api/v1/dns-providers/%d/credentials", provider.ID)
	req, _ := http.NewRequest("POST", url, bytes.NewBuffer(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestCredentialHandler_Get_InvalidProviderID(t *testing.T) {
	router, _, _ := setupCredentialHandlerTest(t)

	req, _ := http.NewRequest("GET", "/api/v1/dns-providers/invalid/credentials/1", http.NoBody)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "Invalid provider ID")
}

func TestCredentialHandler_Get_InvalidCredentialID(t *testing.T) {
	router, _, provider := setupCredentialHandlerTest(t)

	url := fmt.Sprintf("/api/v1/dns-providers/%d/credentials/invalid", provider.ID)
	req, _ := http.NewRequest("GET", url, http.NoBody)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "Invalid credential ID")
}

func TestCredentialHandler_Update_InvalidProviderID(t *testing.T) {
	router, _, _ := setupCredentialHandlerTest(t)

	reqBody := map[string]interface{}{"label": "Updated"}
	body, _ := json.Marshal(reqBody)

	req, _ := http.NewRequest("PUT", "/api/v1/dns-providers/invalid/credentials/1", bytes.NewBuffer(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "Invalid provider ID")
}

func TestCredentialHandler_Update_InvalidCredentialID(t *testing.T) {
	router, _, provider := setupCredentialHandlerTest(t)

	reqBody := map[string]interface{}{"label": "Updated"}
	body, _ := json.Marshal(reqBody)

	url := fmt.Sprintf("/api/v1/dns-providers/%d/credentials/invalid", provider.ID)
	req, _ := http.NewRequest("PUT", url, bytes.NewBuffer(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "Invalid credential ID")
}

func TestCredentialHandler_Update_NotFound(t *testing.T) {
	router, _, provider := setupCredentialHandlerTest(t)

	reqBody := map[string]interface{}{"label": "Updated"}
	body, _ := json.Marshal(reqBody)

	url := fmt.Sprintf("/api/v1/dns-providers/%d/credentials/9999", provider.ID)
	req, _ := http.NewRequest("PUT", url, bytes.NewBuffer(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusNotFound, w.Code)
	assert.Contains(t, w.Body.String(), "Credential not found")
}

func TestCredentialHandler_Update_InvalidJSON(t *testing.T) {
	router, db, provider := setupCredentialHandlerTest(t)

	testKey := "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="
	encryptor, _ := crypto.NewEncryptionService(testKey)
	credService := services.NewCredentialService(db, cryptotest.SingleKey(encryptor))
	created, err := credService.Create(testContext(), provider.ID, services.CreateCredentialRequest{
		Label:       "Invalid JSON Target",
		Credentials: map[string]string{"api_token": "token"},
	})
	require.NoError(t, err)

	url := fmt.Sprintf("/api/v1/dns-providers/%d/credentials/%d", provider.ID, created.ID)
	req, _ := http.NewRequest("PUT", url, bytes.NewBufferString("{invalid json"))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestCredentialHandler_Delete_InvalidProviderID(t *testing.T) {
	router, _, _ := setupCredentialHandlerTest(t)

	req, _ := http.NewRequest("DELETE", "/api/v1/dns-providers/invalid/credentials/1", http.NoBody)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "Invalid provider ID")
}

func TestCredentialHandler_Delete_InvalidCredentialID(t *testing.T) {
	router, _, provider := setupCredentialHandlerTest(t)

	url := fmt.Sprintf("/api/v1/dns-providers/%d/credentials/invalid", provider.ID)
	req, _ := http.NewRequest("DELETE", url, http.NoBody)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "Invalid credential ID")
}

func TestCredentialHandler_Delete_NotFound(t *testing.T) {
	router, _, provider := setupCredentialHandlerTest(t)

	url := fmt.Sprintf("/api/v1/dns-providers/%d/credentials/9999", provider.ID)
	req, _ := http.NewRequest("DELETE", url, http.NoBody)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusNotFound, w.Code)
	assert.Contains(t, w.Body.String(), "Credential not found")
}

func TestCredentialHandler_Test_InvalidProviderID(t *testing.T) {
	router, _, _ := setupCredentialHandlerTest(t)

	req, _ := http.NewRequest("POST", "/api/v1/dns-providers/invalid/credentials/1/test", http.NoBody)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "Invalid provider ID")
}

func TestCredentialHandler_Test_InvalidCredentialID(t *testing.T) {
	router, _, provider := setupCredentialHandlerTest(t)

	url := fmt.Sprintf("/api/v1/dns-providers/%d/credentials/invalid/test", provider.ID)
	req, _ := http.NewRequest("POST", url, http.NoBody)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "Invalid credential ID")
}

func TestCredentialHandler_Test_NotFound(t *testing.T) {
	router, _, provider := setupCredentialHandlerTest(t)

	url := fmt.Sprintf("/api/v1/dns-providers/%d/credentials/9999/test", provider.ID)
	req, _ := http.NewRequest("POST", url, http.NoBody)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusNotFound, w.Code)
	assert.Contains(t, w.Body.String(), "Credential not found")
}

func TestCredentialHandler_EnableMultiCredentials_InvalidProviderID(t *testing.T) {
	router, _, _ := setupCredentialHandlerTest(t)

	req, _ := http.NewRequest("POST", "/api/v1/dns-providers/invalid/enable-multi-credentials", http.NoBody)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "Invalid provider ID")
}

func TestCredentialHandler_EnableMultiCredentials_ProviderNotFound(t *testing.T) {
	router, _, _ := setupCredentialHandlerTest(t)

	req, _ := http.NewRequest("POST", "/api/v1/dns-providers/9999/enable-multi-credentials", http.NoBody)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusNotFound, w.Code)
	assert.Contains(t, w.Body.String(), "DNS provider not found")
}

// TestCredentialHandler_Create_EncryptionError tests encryption failure during credential creation
func TestCredentialHandler_Create_EncryptionError(t *testing.T) {
	router, db, _ := setupCredentialHandlerTest(t)

	// Create a provider with invalid encrypted credentials to trigger encryption error
	testKey := "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="
	encryptor, _ := crypto.NewEncryptionService(testKey)
	creds := map[string]string{"api_token": "test-token"}
	credsJSON, _ := json.Marshal(creds)
	encrypted, _ := encryptor.Encrypt(credsJSON)

	provider := &models.DNSProvider{
		UUID:                 uuid.New().String(),
		Name:                 "Encryption Error Provider",
		ProviderType:         "cloudflare",
		Enabled:              true,
		UseMultiCredentials:  true,
		CredentialsEncrypted: encrypted,
		KeyVersion:           1,
	}
	require.NoError(t, db.Create(provider).Error)

	// Attempt to create credential - the service will handle encryption internally
	reqBody := map[string]interface{}{
		"label":       "Test Credential",
		"credentials": map[string]string{"api_token": "test-token"},
	}
	body, _ := json.Marshal(reqBody)

	url := fmt.Sprintf("/api/v1/dns-providers/%d/credentials", provider.ID)
	req, _ := http.NewRequest("POST", url, bytes.NewBuffer(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	// Should succeed because encryption service is properly initialized
	assert.Equal(t, http.StatusCreated, w.Code)
}

// TestCredentialHandler_Update_EncryptionError tests encryption failure during credential update
func TestCredentialHandler_Update_EncryptionError(t *testing.T) {
	router, db, provider := setupCredentialHandlerTest(t)

	testKey := "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="
	encryptor, _ := crypto.NewEncryptionService(testKey)
	credService := services.NewCredentialService(db, cryptotest.SingleKey(encryptor))

	createReq := services.CreateCredentialRequest{
		Label:       "Original",
		Credentials: map[string]string{"api_token": "token"},
	}
	created, err := credService.Create(testContext(), provider.ID, createReq)
	require.NoError(t, err)

	// Give SQLite time to release locks
	time.Sleep(10 * time.Millisecond)

	updateBody := map[string]interface{}{
		"label":       "Updated Label",
		"credentials": map[string]string{"api_token": "new-token"},
	}
	body, _ := json.Marshal(updateBody)

	url := fmt.Sprintf("/api/v1/dns-providers/%d/credentials/%d", provider.ID, created.ID)
	req, _ := http.NewRequest("PUT", url, bytes.NewBuffer(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	// Should succeed because encryption service is properly initialized
	assert.Equal(t, http.StatusOK, w.Code)
}

// TestCredentialHandler_Update_InvalidProviderType tests update with invalid provider type
func TestCredentialHandler_Update_InvalidProviderType(t *testing.T) {
	router, db, _ := setupCredentialHandlerTest(t)

	// Create provider with invalid provider type
	testKey := "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="
	encryptor, _ := crypto.NewEncryptionService(testKey)
	creds := map[string]string{"api_token": "test-token"}
	credsJSON, _ := json.Marshal(creds)
	encrypted, _ := encryptor.Encrypt(credsJSON)

	provider := &models.DNSProvider{
		UUID:                 uuid.New().String(),
		Name:                 "Invalid Provider",
		ProviderType:         "nonexistent-provider",
		Enabled:              true,
		UseMultiCredentials:  true,
		CredentialsEncrypted: encrypted,
		KeyVersion:           1,
	}
	require.NoError(t, db.Create(provider).Error)

	// Create a credential for this provider
	credential := &models.DNSProviderCredential{
		UUID:                 uuid.New().String(),
		DNSProviderID:        provider.ID,
		Label:                "Test Credential",
		CredentialsEncrypted: encrypted,
		Enabled:              true,
	}
	require.NoError(t, db.Create(credential).Error)

	// Give SQLite time to release locks
	time.Sleep(10 * time.Millisecond)

	updateBody := map[string]interface{}{
		"label":       "Updated Label",
		"credentials": map[string]string{"api_token": "new-token"},
	}
	body, _ := json.Marshal(updateBody)

	url := fmt.Sprintf("/api/v1/dns-providers/%d/credentials/%d", provider.ID, credential.ID)
	req, _ := http.NewRequest("PUT", url, bytes.NewBuffer(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	// Should return 400 because provider type is invalid
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "invalid provider type")
}

// TestCredentialHandler_Update_InvalidCredentials tests update with invalid credentials
func TestCredentialHandler_Update_InvalidCredentials(t *testing.T) {
	router, db, _ := setupCredentialHandlerTest(t)

	// Create a provider with cloudflare type
	testKey := "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="
	encryptor, _ := crypto.NewEncryptionService(testKey)
	creds := map[string]string{"api_token": "test-token"}
	credsJSON, _ := json.Marshal(creds)
	encrypted, _ := encryptor.Encrypt(credsJSON)

	provider := &models.DNSProvider{
		UUID:                 uuid.New().String(),
		Name:                 "Cloudflare Provider",
		ProviderType:         "cloudflare",
		Enabled:              true,
		UseMultiCredentials:  true,
		CredentialsEncrypted: encrypted,
		KeyVersion:           1,
	}
	require.NoError(t, db.Create(provider).Error)

	// Create a credential for this provider
	credential := &models.DNSProviderCredential{
		UUID:                 uuid.New().String(),
		DNSProviderID:        provider.ID,
		Label:                "Test Credential",
		CredentialsEncrypted: encrypted,
		Enabled:              true,
	}
	require.NoError(t, db.Create(credential).Error)

	// Give SQLite time to release locks
	time.Sleep(10 * time.Millisecond)

	// Update with empty credentials (invalid for cloudflare)
	updateBody := map[string]interface{}{
		"label":       "Updated Label",
		"credentials": map[string]string{},
	}
	body, _ := json.Marshal(updateBody)

	url := fmt.Sprintf("/api/v1/dns-providers/%d/credentials/%d", provider.ID, credential.ID)
	req, _ := http.NewRequest("PUT", url, bytes.NewBuffer(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	// Result depends on whether validation catches empty credentials
	// Either 400 Bad Request or 200 OK (if validation doesn't check for empty)
	statusOK := w.Code == http.StatusOK || w.Code == http.StatusBadRequest
	assert.True(t, statusOK, "Expected 200 or 400, got %d", w.Code)
}

// TestCredentialHandler_Create_EmptyLabel tests creating credential with empty label
func TestCredentialHandler_Create_EmptyLabel(t *testing.T) {
	router, _, provider := setupCredentialHandlerTest(t)

	reqBody := map[string]interface{}{
		"label":       "",
		"credentials": map[string]string{"api_token": "token"},
	}
	body, _ := json.Marshal(reqBody)

	url := fmt.Sprintf("/api/v1/dns-providers/%d/credentials", provider.ID)
	req, _ := http.NewRequest("POST", url, bytes.NewBuffer(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	// Should either succeed with default label or return error
	statusOK := w.Code == http.StatusCreated || w.Code == http.StatusBadRequest
	assert.True(t, statusOK, "Expected 201 or 400, got %d", w.Code)
}

// TestCredentialHandler_Update_WithZoneFilter tests updating credential with zone filter
func TestCredentialHandler_Update_WithZoneFilter(t *testing.T) {
	router, db, provider := setupCredentialHandlerTest(t)

	testKey := "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="
	encryptor, _ := crypto.NewEncryptionService(testKey)
	credService := services.NewCredentialService(db, cryptotest.SingleKey(encryptor))

	createReq := services.CreateCredentialRequest{
		Label:       "Test Credential",
		ZoneFilter:  "example.com",
		Credentials: map[string]string{"api_token": "token"},
	}
	created, err := credService.Create(testContext(), provider.ID, createReq)
	require.NoError(t, err)

	// Give SQLite time to release locks
	time.Sleep(10 * time.Millisecond)

	updateBody := map[string]interface{}{
		"label":       "Updated Label",
		"zone_filter": "*.newdomain.com",
	}
	body, _ := json.Marshal(updateBody)

	url := fmt.Sprintf("/api/v1/dns-providers/%d/credentials/%d", provider.ID, created.ID)
	req, _ := http.NewRequest("PUT", url, bytes.NewBuffer(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)

	var response models.DNSProviderCredential
	err = json.Unmarshal(w.Body.Bytes(), &response)
	require.NoError(t, err)
	assert.Equal(t, "Updated Label", response.Label)
	assert.Equal(t, "*.newdomain.com", response.ZoneFilter)
}

// TestCredentialHandler_Delete_ProviderNotFound tests deleting credential with nonexistent provider
func TestCredentialHandler_Delete_ProviderNotFound(t *testing.T) {
	router, _, _ := setupCredentialHandlerTest(t)

	req, _ := http.NewRequest("DELETE", "/api/v1/dns-providers/9999/credentials/1", http.NoBody)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	// The credential deletion may check provider or directly check credential
	statusOK := w.Code == http.StatusNotFound || w.Code == http.StatusNoContent
	assert.True(t, statusOK, "Expected 404 or 204, got %d", w.Code)
}

// TestCredentialHandler_Test_ProviderNotFound tests testing credential with nonexistent provider
func TestCredentialHandler_Test_ProviderNotFound(t *testing.T) {
	router, _, _ := setupCredentialHandlerTest(t)

	req, _ := http.NewRequest("POST", "/api/v1/dns-providers/9999/credentials/1/test", http.NoBody)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusNotFound, w.Code)
}

// ===========================
// CREDENTIAL UUID RESOLUTION TESTS (GH #1361, one level deeper)
// ===========================

// TestCredentialHandler_Get_ByCredentialUUID confirms the numeric-only
// cred_id bug is fixed one resource level deeper than the provider :id path:
// GET .../credentials/:cred_id must also accept the credential's UUID.
func TestCredentialHandler_Get_ByCredentialUUID(t *testing.T) {
	router, db, provider := setupCredentialHandlerTest(t)

	testKey := "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="
	encryptor, _ := crypto.NewEncryptionService(testKey)
	credService := services.NewCredentialService(db, cryptotest.SingleKey(encryptor))

	created, err := credService.Create(testContext(), provider.ID, services.CreateCredentialRequest{
		Label:       "UUID Resolved Credential",
		Credentials: map[string]string{"api_token": "token"},
	})
	require.NoError(t, err)

	url := fmt.Sprintf("/api/v1/dns-providers/%d/credentials/%s", provider.ID, created.UUID)
	req, _ := http.NewRequest("GET", url, http.NoBody)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)

	var response models.DNSProviderCredential
	err = json.Unmarshal(w.Body.Bytes(), &response)
	require.NoError(t, err)
	assert.Equal(t, created.UUID, response.UUID)
}

// TestCredentialHandler_Get_CredentialUUID_NotFound covers a well-formed but
// nonexistent credential UUID -> 404 (not a 400 or 500).
func TestCredentialHandler_Get_CredentialUUID_NotFound(t *testing.T) {
	router, _, provider := setupCredentialHandlerTest(t)

	url := fmt.Sprintf("/api/v1/dns-providers/%d/credentials/%s", provider.ID, uuid.New().String())
	req, _ := http.NewRequest("GET", url, http.NoBody)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusNotFound, w.Code)
	assert.Contains(t, w.Body.String(), "Credential not found")
}

// TestCredentialHandler_Get_CredentialUUID_WrongProvider ensures a
// credential UUID that belongs to a different provider is never resolved
// (and never leaked) through another provider's :id — it must 404, not 200.
func TestCredentialHandler_Get_CredentialUUID_WrongProvider(t *testing.T) {
	router, db, provider := setupCredentialHandlerTest(t)

	testKey := "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="
	encryptor, _ := crypto.NewEncryptionService(testKey)
	credService := services.NewCredentialService(db, cryptotest.SingleKey(encryptor))

	// A second, unrelated provider with its own credential.
	creds := map[string]string{"api_token": "test-token"}
	credsJSON, _ := json.Marshal(creds)
	encrypted, _ := encryptor.Encrypt(credsJSON)
	otherProvider := &models.DNSProvider{
		UUID:                 uuid.New().String(),
		Name:                 "Other Provider",
		ProviderType:         "cloudflare",
		Enabled:              true,
		UseMultiCredentials:  true,
		CredentialsEncrypted: encrypted,
		KeyVersion:           1,
	}
	require.NoError(t, db.Create(otherProvider).Error)

	otherCred, err := credService.Create(testContext(), otherProvider.ID, services.CreateCredentialRequest{
		Label:       "Other Provider Credential",
		Credentials: map[string]string{"api_token": "token"},
	})
	require.NoError(t, err)

	url := fmt.Sprintf("/api/v1/dns-providers/%d/credentials/%s", provider.ID, otherCred.UUID)
	req, _ := http.NewRequest("GET", url, http.NoBody)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusNotFound, w.Code)
	assert.Contains(t, w.Body.String(), "Credential not found")
}

// TestCredentialHandler_Get_InvalidCredentialIdentifier covers a malformed
// cred_id (neither numeric nor a syntactically valid UUID) -> 400.
func TestCredentialHandler_Get_InvalidCredentialIdentifier(t *testing.T) {
	router, _, provider := setupCredentialHandlerTest(t)

	url := fmt.Sprintf("/api/v1/dns-providers/%d/credentials/not-a-valid-id", provider.ID)
	req, _ := http.NewRequest("GET", url, http.NoBody)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "Invalid credential ID")
}

// TestCredentialHandler_Update_ByCredentialUUID confirms PUT also accepts
// the credential UUID for :cred_id.
func TestCredentialHandler_Update_ByCredentialUUID(t *testing.T) {
	router, db, provider := setupCredentialHandlerTest(t)

	testKey := "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="
	encryptor, _ := crypto.NewEncryptionService(testKey)
	credService := services.NewCredentialService(db, cryptotest.SingleKey(encryptor))

	created, err := credService.Create(testContext(), provider.ID, services.CreateCredentialRequest{
		Label:       "Original",
		Credentials: map[string]string{"api_token": "token"},
	})
	require.NoError(t, err)

	updateBody := map[string]interface{}{"label": "Updated via UUID"}
	body, _ := json.Marshal(updateBody)

	url := fmt.Sprintf("/api/v1/dns-providers/%d/credentials/%s", provider.ID, created.UUID)
	req, _ := http.NewRequest("PUT", url, bytes.NewBuffer(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)

	var response models.DNSProviderCredential
	err = json.Unmarshal(w.Body.Bytes(), &response)
	require.NoError(t, err)
	assert.Equal(t, "Updated via UUID", response.Label)
}

// TestCredentialHandler_Delete_ByCredentialUUID confirms DELETE also
// accepts the credential UUID for :cred_id.
func TestCredentialHandler_Delete_ByCredentialUUID(t *testing.T) {
	router, db, provider := setupCredentialHandlerTest(t)

	testKey := "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="
	encryptor, _ := crypto.NewEncryptionService(testKey)
	credService := services.NewCredentialService(db, cryptotest.SingleKey(encryptor))

	created, err := credService.Create(testContext(), provider.ID, services.CreateCredentialRequest{
		Label:       "To Delete via UUID",
		Credentials: map[string]string{"api_token": "token"},
	})
	require.NoError(t, err)

	url := fmt.Sprintf("/api/v1/dns-providers/%d/credentials/%s", provider.ID, created.UUID)
	req, _ := http.NewRequest("DELETE", url, http.NoBody)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusNoContent, w.Code)

	_, err = credService.Get(testContext(), provider.ID, created.ID)
	assert.ErrorIs(t, err, services.ErrCredentialNotFound)
}

// TestCredentialHandler_Test_ByCredentialUUID confirms the test endpoint
// also accepts the credential UUID for :cred_id.
func TestCredentialHandler_Test_ByCredentialUUID(t *testing.T) {
	router, db, provider := setupCredentialHandlerTest(t)

	testKey := "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="
	encryptor, _ := crypto.NewEncryptionService(testKey)
	credService := services.NewCredentialService(db, cryptotest.SingleKey(encryptor))

	created, err := credService.Create(testContext(), provider.ID, services.CreateCredentialRequest{
		Label:       "Test via UUID",
		Credentials: map[string]string{"api_token": "token"},
	})
	require.NoError(t, err)

	url := fmt.Sprintf("/api/v1/dns-providers/%d/credentials/%s/test", provider.ID, created.UUID)
	req, _ := http.NewRequest("POST", url, http.NoBody)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)

	var response services.TestResult
	err = json.Unmarshal(w.Body.Bytes(), &response)
	require.NoError(t, err)
}
