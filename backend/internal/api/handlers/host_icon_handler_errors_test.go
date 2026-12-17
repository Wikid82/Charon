package handlers

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/hosticon"
	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/services"
)

// refuseIconWrites installs a SQLite trigger that aborts every statement of kind ("INSERT" or "DELETE") on the icon
// table, so the icon service fails the way a storage error would.
func refuseIconWrites(t *testing.T, e *hostIconEnv, kind string) {
	t.Helper()
	require.NoError(t, e.db.Exec("CREATE TRIGGER refuse_icon_"+kind+" BEFORE "+kind+
		" ON proxy_host_icons BEGIN SELECT RAISE(ABORT, 'refused by test'); END;").Error)
}

// breakIconTable replaces the icon table with one that has no proxy_host_id column, so every icon read fails.
func breakIconTable(t *testing.T, e *hostIconEnv) {
	t.Helper()
	require.NoError(t, e.db.Migrator().DropTable(&models.ProxyHostIcon{}))
	require.NoError(t, e.db.Exec("CREATE TABLE proxy_host_icons (id integer PRIMARY KEY)").Error)
}

func TestHostIcon_PutMalformedJSONIsRejected(t *testing.T) {
	e := newHostIconEnv(t, "")
	w := e.do(http.MethodPut, e.iconPath(), strings.NewReader("{not json"), "application/json", nil)
	requireIconError(t, w, http.StatusBadRequest, iconCodeSourceInvalid)
}

func TestHostIcon_UploadEmptyFileIsRejected(t *testing.T) {
	e := newHostIconEnv(t, "")
	w := e.uploadIcon(t, []byte{})
	requireIconError(t, w, http.StatusBadRequest, iconCodeImageInvalid)
}

func TestHostIcon_StorageErrorsAreInternalErrors(t *testing.T) {
	t.Run("save", func(t *testing.T) {
		e := newHostIconEnv(t, "")
		refuseIconWrites(t, e, "INSERT")
		w := e.putJSON(t, map[string]string{"source": "emoji", "emoji": "🎁"})
		require.Equal(t, http.StatusInternalServerError, w.Code, w.Body.String())
		assert.NotContains(t, w.Body.String(), "refused by test", "storage detail is not sent to the client")
	})

	t.Run("delete", func(t *testing.T) {
		e := newHostIconEnv(t, "")
		w := e.putJSON(t, map[string]string{"source": "emoji", "emoji": "🎁"})
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		refuseIconWrites(t, e, "DELETE")

		w = e.do(http.MethodDelete, e.iconPath(), nil, "", nil)
		require.Equal(t, http.StatusInternalServerError, w.Code, w.Body.String())
	})

	t.Run("serve", func(t *testing.T) {
		e := newHostIconEnv(t, "")
		breakIconTable(t, e)
		w := e.do(http.MethodGet, e.serveURL(), nil, "", nil)
		require.Equal(t, http.StatusInternalServerError, w.Code, w.Body.String())
	})

	t.Run("host lookup", func(t *testing.T) {
		e := newHostIconEnv(t, "")
		require.NoError(t, e.db.Migrator().DropTable(&models.ProxyHostIcon{}, &models.ProxyHost{}))
		w := e.do(http.MethodGet, e.iconPath(), nil, "", nil)
		require.Equal(t, http.StatusInternalServerError, w.Code, w.Body.String())
	})
}

func TestHostIcon_ServeToAPassthroughCallerWithNoUserRowIsNotFound(t *testing.T) {
	e := newHostIconEnv(t, "")
	w := e.uploadIcon(t, iconPNG(t, 16, 16))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	w = e.do(http.MethodGet, e.serveURL(), nil, "", map[string]string{
		"X-Test-Role": string(models.RolePassthrough),
		"X-Test-User": "999",
	})
	requireIconError(t, w, http.StatusNotFound, iconCodeNotFound)
}

func TestRespondIconErrorMapsServiceAndSizeErrors(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{name: "host gone", err: services.ErrHostNotFound, status: http.StatusNotFound},
		{name: "file too large", err: ErrFileTooLarge, status: http.StatusRequestEntityTooLarge, code: iconCodeTooLarge},
		{name: "image too large", err: hosticon.ErrTooLarge, status: http.StatusRequestEntityTooLarge, code: iconCodeTooLarge},
		{name: "unknown", err: errors.New("disk on fire"), status: http.StatusInternalServerError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodGet, "/", http.NoBody)

			respondIconError(c, tc.err)

			require.Equal(t, tc.status, w.Code, w.Body.String())
			if tc.code != "" {
				assert.Equal(t, tc.code, decodeIconBody(t, w)["error_code"])
			}
			assert.NotContains(t, w.Body.String(), "disk on fire")
		})
	}
}
