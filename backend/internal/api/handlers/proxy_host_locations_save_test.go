package handlers

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/models"
)

// locationPathsOf returns the stored paths of a host's locations, ordered by id.
func locationPathsOf(t *testing.T, db *gorm.DB, hostID uint) []string {
	t.Helper()
	var rows []models.Location
	require.NoError(t, db.Where("proxy_host_id = ?", hostID).Order("id").Find(&rows).Error)
	paths := make([]string, 0, len(rows))
	for _, row := range rows {
		paths = append(paths, row.Path)
	}
	return paths
}

// TestProxyHostUpdateLocationsOmittedOrNullKeepsTheStoredSet: an omitted or null locations list leaves the rows alone.
func TestProxyHostUpdateLocationsOmittedOrNullKeepsTheStoredSet(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		body map[string]any
	}{
		{name: "omitted", body: map[string]any{"name": "kept-omitted"}},
		{name: "null", body: map[string]any{"name": "kept-null", "locations": nil}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			db := openHostRestoreDB(t)
			host := seedHost(t, db, "kept-"+tc.name)
			f := newHostRestoreFixture(t, db, string(models.RoleAdmin), &refusingApplier{})

			w := f.do(t, http.MethodPut, "/api/v1/proxy-hosts/"+host.UUID, tc.body)

			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			assert.Equal(t, []string{"/a", "/b"}, locationPathsOf(t, db, host.ID))
		})
	}
}

// TestProxyHostUpdateIgnoresClientProxyHostID: a proxy_host_id sent by the client is neither stored nor returned.
func TestProxyHostUpdateIgnoresClientProxyHostID(t *testing.T) {
	t.Parallel()
	db := openHostRestoreDB(t)
	host := seedHost(t, db, "owner-ignored")
	other := seedHost(t, db, "owner-other")
	f := newHostRestoreFixture(t, db, string(models.RoleAdmin), &refusingApplier{})

	w := f.do(t, http.MethodPut, "/api/v1/proxy-hosts/"+host.UUID, map[string]any{
		"locations": []map[string]any{{"path": "/n", "forward_host": "10.0.0.5", "forward_port": 9100, "proxy_host_id": other.ID}},
	})

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.NotContains(t, w.Body.String(), "proxy_host_id")
	var rows []models.Location
	require.NoError(t, db.Where("path = ?", "/n").Find(&rows).Error)
	require.Len(t, rows, 1)
	assert.Equal(t, host.ID, rows[0].ProxyHostID)
	assert.Equal(t, []string{"/a", "/b"}, locationPathsOf(t, db, other.ID), "the other host keeps its locations")
}

// TestProxyHostUpdateLocationsOnAPathPrefixedHostAreRefused: a host with a path prefix cannot take custom locations.
func TestProxyHostUpdateLocationsOnAPathPrefixedHostAreRefused(t *testing.T) {
	t.Parallel()
	db := openHostRestoreDB(t)
	host := seedHost(t, db, "prefixed")
	require.NoError(t, db.Model(&models.ProxyHost{}).Where("id = ?", host.ID).Update("path_prefix", "/web").Error)
	f := newHostRestoreFixture(t, db, string(models.RoleAdmin), &refusingApplier{})

	w := f.do(t, http.MethodPut, "/api/v1/proxy-hosts/"+host.UUID, map[string]any{
		"locations": []map[string]any{{"path": "/n", "forward_host": "10.0.0.5", "forward_port": 9100}},
	})

	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.Equal(t, "a proxy host with a path cannot also have custom locations", decodeBody(t, w)["error"])
}

// TestProxyHostUpdateLocationsByAStandardUserAreSaved: a non-admin caller may send locations.
func TestProxyHostUpdateLocationsByAStandardUserAreSaved(t *testing.T) {
	t.Parallel()
	db := openHostRestoreDB(t)
	host := seedHost(t, db, "standard-user")
	f := newHostRestoreFixture(t, db, string(models.RoleUser), &refusingApplier{})

	w := f.do(t, http.MethodPut, "/api/v1/proxy-hosts/"+host.UUID, map[string]any{
		"locations": []map[string]any{{"path": "/only", "forward_host": "10.0.0.5", "forward_port": 9100}},
	})

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, []string{"/only"}, locationPathsOf(t, db, host.ID))
}

// TestProxyHostUpdateLocationStorageFailureIsA500WithoutDriverText: a refused location write answers 500 and the
// response carries no driver text.
func TestProxyHostUpdateLocationStorageFailureIsA500WithoutDriverText(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, kind string
		body       map[string]any
	}{
		{name: "delete", kind: "DELETE", body: map[string]any{"locations": []any{}}},
		{name: "insert", kind: "INSERT", body: map[string]any{"locations": []map[string]any{{"path": "/n", "forward_host": "10.0.0.5", "forward_port": 9100}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			db := openHostRestoreDB(t)
			host := seedHost(t, db, "storage-"+tc.name)
			require.NoError(t, db.Exec("CREATE TRIGGER refuse_"+tc.kind+"_locations BEFORE "+tc.kind+" ON locations BEGIN SELECT RAISE(ABORT, 'refused by test'); END;").Error)
			f := newHostRestoreFixture(t, db, string(models.RoleAdmin), &refusingApplier{})

			w := f.do(t, http.MethodPut, "/api/v1/proxy-hosts/"+host.UUID, tc.body)

			require.Equal(t, http.StatusInternalServerError, w.Code, w.Body.String())
			assert.NotContains(t, w.Body.String(), "refused by test")
			assert.Equal(t, []string{"/a", "/b"}, locationPathsOf(t, db, host.ID))
		})
	}
}
