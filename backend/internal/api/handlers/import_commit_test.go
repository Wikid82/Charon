package handlers

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Wikid82/charon/backend/internal/caddy"
	"github.com/Wikid82/charon/backend/internal/models"
	"github.com/Wikid82/charon/backend/internal/services"
)

// commitFakeService records the hosts written by commitImportedHosts.
type commitFakeService struct {
	hosts       []models.ProxyHost
	created     []models.ProxyHost
	updated     []models.ProxyHost
	createErrBy map[string]error
	listErr     error
}

func (f *commitFakeService) Create(host *models.ProxyHost) error { return nil }
func (f *commitFakeService) Update(host *models.ProxyHost) error { return nil }

func (f *commitFakeService) List() ([]models.ProxyHost, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	return f.hosts, nil
}

func (f *commitFakeService) CreateImported(_ *services.ImportNameBudget, host *models.ProxyHost) error {
	if err := f.createErrBy[host.DomainNames]; err != nil {
		return err
	}
	f.created = append(f.created, *host)
	return nil
}

func (f *commitFakeService) UpdateImported(_ *services.ImportNameBudget, host *models.ProxyHost) error {
	f.updated = append(f.updated, *host)
	return nil
}

func newCommitTestContext(t *testing.T) (*gin.Context, *httptest.ResponseRecorder) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/", http.NoBody)
	return c, w
}

func parsedHost(domain, dest string) caddy.ParsedHost {
	return caddy.ParsedHost{DomainNames: domain, ForwardScheme: "http", ForwardHost: dest, ForwardPort: 80}
}

func TestCommitImportedHosts_CountsEachResolution(t *testing.T) {
	svc := &commitFakeService{}
	c, _ := newCommitTestContext(t)
	parsed := []caddy.ParsedHost{
		parsedHost("skip.example.com", "a"),
		parsedHost("keep.example.com", "b"),
		parsedHost("new.example.com", "c"),
	}

	res, ok := commitImportedHosts(c, svc, parsed, map[string]string{
		"skip.example.com": "skip",
		"keep.example.com": "keep",
	}, nil)

	require.True(t, ok)
	assert.Equal(t, 2, res.Skipped)
	assert.Equal(t, 1, res.Created)
	assert.Equal(t, 0, res.Updated)
	assert.Empty(t, res.Errors)
	require.Len(t, svc.created, 1)
	assert.Equal(t, "new.example.com", svc.created[0].DomainNames)
	assert.NotEmpty(t, svc.created[0].UUID)
}

func TestCommitImportedHosts_RenameAppendsSuffixAndNameApplies(t *testing.T) {
	svc := &commitFakeService{}
	c, _ := newCommitTestContext(t)

	res, ok := commitImportedHosts(c, svc, []caddy.ParsedHost{parsedHost("app.example.com", "a")},
		map[string]string{"app.example.com": "rename"},
		map[string]string{"app.example.com": "Custom"})

	require.True(t, ok)
	assert.Equal(t, 1, res.Created)
	require.Len(t, svc.created, 1)
	assert.Equal(t, "app.example.com-imported", svc.created[0].DomainNames)
	assert.Equal(t, "Custom", svc.created[0].Name)
}

func TestCommitImportedHosts_OverwriteUpdatesOverlappingHost(t *testing.T) {
	existing := models.ProxyHost{
		ID:            7,
		UUID:          "existing-uuid",
		DomainNames:   "app.example.com",
		CertificateID: ptrUint(3),
	}
	svc := &commitFakeService{hosts: []models.ProxyHost{existing}}
	c, _ := newCommitTestContext(t)

	res, ok := commitImportedHosts(c, svc, []caddy.ParsedHost{parsedHost("app.example.com", "a")},
		map[string]string{"app.example.com": "overwrite"}, nil)

	require.True(t, ok)
	assert.Equal(t, 1, res.Updated)
	assert.Equal(t, 0, res.Created)
	require.Len(t, svc.updated, 1)
	assert.Equal(t, existing.ID, svc.updated[0].ID)
	assert.Equal(t, existing.UUID, svc.updated[0].UUID)
	assert.Equal(t, existing.CertificateID, svc.updated[0].CertificateID)
	assert.Empty(t, svc.created)
}

func TestCommitImportedHosts_OverwriteWithoutMatchCreates(t *testing.T) {
	svc := &commitFakeService{}
	c, _ := newCommitTestContext(t)

	res, ok := commitImportedHosts(c, svc, []caddy.ParsedHost{parsedHost("app.example.com", "a")},
		map[string]string{"app.example.com": "overwrite"}, nil)

	require.True(t, ok)
	assert.Equal(t, 1, res.Created)
	assert.Equal(t, 0, res.Updated)
	assert.Empty(t, svc.updated)
	require.Len(t, svc.created, 1)
}

func TestCommitImportedHosts_WriteErrorsAreCollected(t *testing.T) {
	svc := &commitFakeService{createErrBy: map[string]error{"bad.example.com": errors.New("boom")}}
	c, _ := newCommitTestContext(t)

	res, ok := commitImportedHosts(c, svc, []caddy.ParsedHost{
		parsedHost("bad.example.com", "a"),
		parsedHost("good.example.com", "b"),
	}, nil, nil)

	require.True(t, ok)
	assert.Equal(t, 1, res.Created)
	require.Len(t, res.Errors, 1)
	assert.Contains(t, res.Errors[0], "bad.example.com")
}

func TestCommitImportedHosts_NoErrorsIsEmptySliceNotNil(t *testing.T) {
	svc := &commitFakeService{}
	c, _ := newCommitTestContext(t)

	res, ok := commitImportedHosts(c, svc, nil, nil, nil)

	require.True(t, ok)
	assert.NotNil(t, res.Errors)
	assert.Empty(t, res.Errors)
}

func TestCommitImportedHosts_ListFailureFailsClosed(t *testing.T) {
	svc := &commitFakeService{listErr: errors.New("db down")}
	c, w := newCommitTestContext(t)

	res, ok := commitImportedHosts(c, svc, []caddy.ParsedHost{parsedHost("app.example.com", "a")}, nil, nil)

	assert.False(t, ok)
	assert.Equal(t, importCommitResult{}, res)
	assert.Equal(t, http.StatusInternalServerError, w.Code)
	assert.Empty(t, svc.created)
}
