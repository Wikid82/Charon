package services

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/styxworks/charon/backend/internal/models"
)

// ErrHostNotFound reports that the proxy host an icon belongs to does not exist (any more).
var ErrHostNotFound = errors.New("proxy host not found")

// ErrIconNotFound reports that a proxy host has no icon row.
var ErrIconNotFound = errors.New("proxy host icon not found")

// iconVersionLength is how many leading hex characters of the SHA256 form the ?v= cache-busting version.
const iconVersionLength = 8

// IconView is the client view of a host's icon. Only the fields of Source are set. It is shared by the launcher, the
// management icon routes and the uptime summary.
type IconView struct {
	Source     models.IconSource `json:"source"`
	URL        string            `json:"url,omitempty"`        // image sources
	SourceRef  string            `json:"source_ref,omitempty"` // selfhst only; management responses only
	LucideName string            `json:"lucide_name,omitempty"`
	FgColor    string            `json:"fg_color,omitempty"`
	BgColor    string            `json:"bg_color,omitempty"`
	Emoji      string            `json:"emoji,omitempty"`
}

// HostIconService stores and reads the one icon each proxy host may have.
type HostIconService struct {
	db *gorm.DB
}

// NewHostIconService returns a HostIconService backed by db.
func NewHostIconService(db *gorm.DB) *HostIconService {
	return &HostIconService{db: db}
}

// Set replaces the host's icon with icon. Image sources get their SHA256 computed from Data here. Set does no network
// or image work: callers pass a finished row. The host is checked inside the write transaction, so a host deleted
// while its icon was being prepared yields ErrHostNotFound rather than a foreign-key error.
func (s *HostIconService) Set(hostID uint, icon models.ProxyHostIcon) (*models.ProxyHostIcon, error) {
	if icon.Source.IsImage() {
		sum := sha256.Sum256(icon.Data)
		icon.SHA256 = hex.EncodeToString(sum[:])
	}
	if err := icon.Validate(); err != nil {
		return nil, fmt.Errorf("validate icon of proxy host %d: %w", hostID, err)
	}

	var saved models.ProxyHostIcon
	err := WithWriteLock(s.db, &models.ProxyHostIcon{}, func(tx *gorm.DB) error {
		var host models.ProxyHost
		if err := tx.Select("id").Where("id = ?", hostID).First(&host).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrHostNotFound
			}
			return fmt.Errorf("read proxy host %d: %w", hostID, err)
		}

		row := icon
		row.ProxyHostID = hostID

		var existing models.ProxyHostIcon
		err := tx.Select("id", "uuid", "created_at").Where("proxy_host_id = ?", hostID).First(&existing).Error
		switch {
		case err == nil:
			// Replace in place: keep the row's id, UUID and creation time, and write every column so a source switch
			// clears the previous source's columns.
			row.ID = existing.ID
			row.UUID = existing.UUID
			row.CreatedAt = existing.CreatedAt
			if saveErr := tx.Select("*").Omit(clause.Associations).Save(&row).Error; saveErr != nil {
				return fmt.Errorf("replace icon of proxy host %d: %w", hostID, saveErr)
			}
		case errors.Is(err, gorm.ErrRecordNotFound):
			row.UUID = uuid.NewString()
			if createErr := tx.Omit(clause.Associations).Create(&row).Error; createErr != nil {
				return fmt.Errorf("create icon of proxy host %d: %w", hostID, createErr)
			}
		default:
			return fmt.Errorf("read icon of proxy host %d: %w", hostID, err)
		}
		saved = row
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &saved, nil
}

// Get returns the host's icon including its image bytes. It returns ErrIconNotFound when there is none.
func (s *HostIconService) Get(hostID uint) (*models.ProxyHostIcon, error) {
	return s.find(s.db, hostID, false)
}

// Meta returns the host's icon without its image bytes. It returns ErrIconNotFound when there is none.
func (s *HostIconService) Meta(hostID uint) (*models.ProxyHostIcon, error) {
	return s.find(s.db, hostID, true)
}

// find reads one icon row, leaving out the image bytes when omitData is set.
func (s *HostIconService) find(db *gorm.DB, hostID uint, omitData bool) (*models.ProxyHostIcon, error) {
	query := db.Where("proxy_host_id = ?", hostID)
	if omitData {
		query = query.Omit("data")
	}
	var icon models.ProxyHostIcon
	if err := query.First(&icon).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrIconNotFound
		}
		return nil, fmt.Errorf("read icon of proxy host %d: %w", hostID, err)
	}
	return &icon, nil
}

// Delete removes the host's icon row. Deleting when there is no icon is not an error.
func (s *HostIconService) Delete(hostID uint) error {
	return WithWriteLock(s.db, &models.ProxyHostIcon{}, func(tx *gorm.DB) error {
		if err := tx.Where("proxy_host_id = ?", hostID).Delete(&models.ProxyHostIcon{}).Error; err != nil {
			return fmt.Errorf("delete icon of proxy host %d: %w", hostID, err)
		}
		return nil
	})
}

// iconViewQuery joins each icon to its host's UUID in one query. It never selects the image bytes.
const iconViewQuery = `SELECT i.proxy_host_id AS proxy_host_id, h.uuid AS host_uuid, i.source AS source,
	i.sha256 AS sha256, i.lucide_name AS lucide_name, i.fg_color AS fg_color, i.bg_color AS bg_color, i.emoji AS emoji
	FROM proxy_host_icons i JOIN proxy_hosts h ON h.id = i.proxy_host_id
	WHERE i.proxy_host_id IN ?`

// iconViewRow is one row of iconViewQuery.
type iconViewRow struct {
	ProxyHostID uint
	HostUUID    string
	Source      models.IconSource
	SHA256      string `gorm:"column:sha256"`
	LucideName  string
	FgColor     string
	BgColor     string
	Emoji       string
}

// Views returns the launcher-style IconView of each listed host that has an icon, keyed by proxy host id. Hosts
// without an icon are absent. It is one query, and it never reads image bytes.
func (s *HostIconService) Views(ctx context.Context, hostIDs []uint) (map[uint]IconView, error) {
	views := make(map[uint]IconView, len(hostIDs))
	if len(hostIDs) == 0 {
		return views, nil
	}
	var rows []iconViewRow
	if err := s.db.WithContext(ctx).Raw(iconViewQuery, hostIDs).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("read icon views: %w", err)
	}
	for _, row := range rows {
		icon := &models.ProxyHostIcon{
			Source:     row.Source,
			SHA256:     row.SHA256,
			LucideName: row.LucideName,
			FgColor:    row.FgColor,
			BgColor:    row.BgColor,
			Emoji:      row.Emoji,
		}
		views[row.ProxyHostID] = ViewOf(row.HostUUID, icon, false)
	}
	return views, nil
}

// ViewOf builds the IconView of one icon. withSourceRef is true for management responses only.
func ViewOf(hostUUID string, icon *models.ProxyHostIcon, withSourceRef bool) IconView {
	view := IconView{Source: icon.Source}
	switch icon.Source {
	case models.IconSourceSelfhst, models.IconSourceUpload:
		version := icon.SHA256
		if len(version) > iconVersionLength {
			version = version[:iconVersionLength]
		}
		view.URL = IconURL(hostUUID, version)
		if withSourceRef && icon.Source == models.IconSourceSelfhst {
			view.SourceRef = icon.SourceRef
		}
	case models.IconSourceLucide:
		view.LucideName = icon.LucideName
		view.FgColor = icon.FgColor
		view.BgColor = icon.BgColor
	case models.IconSourceEmoji:
		view.Emoji = icon.Emoji
	}
	return view
}

// IconURL returns the same-origin path that serves a host's image icon. version is the cache-busting prefix of the
// icon's SHA256.
func IconURL(hostUUID, version string) string {
	return "/api/v1/auth/host-icons/" + hostUUID + "?v=" + version
}
