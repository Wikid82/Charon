package routes

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/styxworks/charon/backend/internal/models"
)

// TestSchemaModels_ListsProxyHostFamilyOnce describes the shared model list: the proxy host family is present and no
// model type appears twice.
func TestSchemaModels_ListsProxyHostFamilyOnce(t *testing.T) {
	seen := make(map[reflect.Type]bool)
	for _, m := range schemaModels() {
		typ := reflect.TypeOf(m)
		assert.False(t, seen[typ], fmt.Sprintf("model %s listed twice", typ))
		seen[typ] = true
	}

	for _, want := range []any{&models.ProxyHost{}, &models.Location{}, &models.ProxyHostIcon{}, &models.UserPermittedHost{}, &models.RedirectionHost{}} {
		assert.True(t, seen[reflect.TypeOf(want)], fmt.Sprintf("missing %T", want))
	}
}
