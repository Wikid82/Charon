package services

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/models"
)

// LauncherHost is one tile of the pass-through launcher: a host the caller may open, with the address to open it at.
type LauncherHost struct {
	UUID string    `json:"uuid"`
	Name string    `json:"name"`
	URL  string    `json:"url"`
	Icon *IconView `json:"icon"` // null when the host has no icon
}

// launcherHostColumns are the only proxy host columns the launcher reads.
var launcherHostColumns = []string{"id", "uuid", "name", "domain_names", "ssl_forced"}

// LauncherHosts lists the hosts user may open from the launcher (R6, R7): enabled hosts with at least one
// non-wildcard domain that pass CanAccessHost, sorted by display name (case-insensitive). The caller must have
// loaded user.PermittedHosts. It runs two queries: the enabled hosts, then the icon views of the hosts that remain.
func LauncherHosts(ctx context.Context, db *gorm.DB, icons *HostIconService, user *models.User) ([]LauncherHost, error) {
	var enabled []models.ProxyHost
	if err := db.WithContext(ctx).Select(launcherHostColumns).Where("enabled = ?", true).Find(&enabled).Error; err != nil {
		return nil, fmt.Errorf("list enabled proxy hosts: %w", err)
	}

	type candidate struct {
		host   *models.ProxyHost
		domain string
	}
	candidates := make([]candidate, 0, len(enabled))
	ids := make([]uint, 0, len(enabled))
	for i := range enabled {
		host := &enabled[i]
		domain := host.LaunchDomain()
		if domain == "" || !user.CanAccessHost(host.ID) {
			continue
		}
		candidates = append(candidates, candidate{host: host, domain: domain})
		ids = append(ids, host.ID)
	}

	views, err := icons.Views(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("read launcher icons: %w", err)
	}

	result := make([]LauncherHost, 0, len(candidates))
	for _, c := range candidates {
		entry := LauncherHost{
			UUID: c.host.UUID,
			Name: c.host.DisplayName(c.domain),
			URL:  c.host.PublicURL(c.domain),
		}
		if view, ok := views[c.host.ID]; ok {
			entry.Icon = &view
		}
		result = append(result, entry)
	}

	sort.SliceStable(result, func(i, j int) bool {
		return strings.ToLower(result[i].Name) < strings.ToLower(result[j].Name)
	})
	return result, nil
}
