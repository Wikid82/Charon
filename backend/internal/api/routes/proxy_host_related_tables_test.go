package routes

import (
	"sort"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm/schema"
)

// proxyHostRelatedTables is the recorded decision for every table that references proxy_hosts, as the duplicate
// feature copies them (services/proxyhost_duplicate.go). A new reference fails TestProxyHostRelatedTables until its
// decision is recorded here and handled in the duplicate code.
var proxyHostRelatedTables = map[string]string{
	"locations":            "copied",
	"proxy_host_icons":     "copied",
	"user_permitted_hosts": "copied",
	"uptime_monitors":      "not copied",
}

// TestProxyHostRelatedTables (B-T12) walks the schema of every auto-migrated model and collects the tables that
// reference proxy_hosts: the has-many and has-one relations declared on ProxyHost, the belongs-to and many-to-many
// relations that point at it, and any table with a proxy_host_id column.
func TestProxyHostRelatedTables(t *testing.T) {
	found := make(map[string]bool)
	cache := &sync.Map{}
	for _, model := range schemaModels() {
		s, err := schema.Parse(model, cache, &schema.NamingStrategy{})
		require.NoError(t, err)

		if s.Table == "proxy_hosts" {
			// ProxyHost's own references out to other tables are not inbound references; only its children are.
			for _, rel := range s.Relationships.Relations {
				if rel.Type == schema.HasOne || rel.Type == schema.HasMany {
					found[rel.FieldSchema.Table] = true
				}
			}
			continue
		}

		for _, rel := range s.Relationships.Relations {
			if rel.FieldSchema == nil || rel.FieldSchema.Table != "proxy_hosts" {
				continue
			}
			switch rel.Type {
			case schema.BelongsTo:
				found[s.Table] = true
			case schema.Many2Many:
				found[rel.JoinTable.Table] = true
			}
		}
		for _, field := range s.Fields {
			if field.DBName == "proxy_host_id" {
				found[s.Table] = true
			}
		}
	}

	var got []string
	for table := range found {
		got = append(got, table)
	}
	var want []string
	for table := range proxyHostRelatedTables {
		want = append(want, table)
	}
	sort.Strings(got)
	sort.Strings(want)
	assert.Equal(t, want, got, "a table references proxy_hosts without a recorded disposition: decide copied or not copied "+
		"in services/proxyhost_duplicate.go and add it to proxyHostRelatedTables")
}
