package services

import (
	"github.com/styxworks/charon/backend/internal/testutil"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/styxworks/charon/backend/internal/models"
)

func TestNotificationService_TemplateCRUD(t *testing.T) {
	t.Parallel()

	db := testutil.OpenMemoryDB(t)
	require.NoError(t, db.AutoMigrate(&models.NotificationTemplate{}))

	svc := NewNotificationService(db, nil)

	tmpl := &models.NotificationTemplate{
		Name:        "Custom",
		Description: "initial description",
		Config:      `{"message":"hello"}`,
		Template:    "custom",
	}

	require.NoError(t, svc.CreateTemplate(tmpl))
	require.NotEmpty(t, tmpl.ID)

	fetched, err := svc.GetTemplate(tmpl.ID)
	require.NoError(t, err)
	assert.Equal(t, tmpl.Name, fetched.Name)
	assert.Equal(t, tmpl.Description, fetched.Description)

	tmpl.Description = "updated description"
	require.NoError(t, svc.UpdateTemplate(tmpl))

	list, err := svc.ListTemplates()
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, "updated description", list[0].Description)

	require.NoError(t, svc.DeleteTemplate(tmpl.ID))
	list, err = svc.ListTemplates()
	require.NoError(t, err)
	assert.Empty(t, list)
}
