package services

import (
	"errors"
	"fmt"

	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/database"
	"github.com/styxworks/charon/backend/internal/models"
)

// readRedirectionHost reads the stored redirection host with id through tx, without preloads.
func readRedirectionHost(tx *gorm.DB, id uint) (models.RedirectionHost, error) {
	var host models.RedirectionHost
	if err := tx.Where("id = ?", id).First(&host).Error; err != nil {
		return models.RedirectionHost{}, fmt.Errorf("read redirection host %d: %w", id, err)
	}
	return host, nil
}

// Snapshot returns the stored state of a redirection host.
func (s *RedirectionHostService) Snapshot(id uint) (models.RedirectionHost, error) {
	return readRedirectionHost(s.db, id)
}

// CreateAsSnapshot is CreateAs that also returns the stored state the create left, read in the same write-locked
// transaction (see ProxyHostService.CreateAsSnapshot).
func (s *RedirectionHostService) CreateAsSnapshot(host *models.RedirectionHost, admin bool) (models.RedirectionHost, error) {
	var written models.RedirectionHost
	err := WithWriteLock(s.db, &models.RedirectionHost{}, func(tx *gorm.DB) error {
		if err := s.checkHostWrite(tx, host, 0, admin); err != nil {
			return err
		}
		if err := tx.Create(host).Error; err != nil {
			return err
		}
		var readErr error
		written, readErr = readRedirectionHost(tx, host.ID)
		return readErr
	})
	return written, err
}

// UpdateAsSnapshot is UpdateAs that also returns the stored state the update replaced (before) and the state it left
// (written), both read in the same write-locked transaction as the write.
func (s *RedirectionHostService) UpdateAsSnapshot(host *models.RedirectionHost, admin bool) (before, written models.RedirectionHost, err error) {
	err = WithWriteLock(s.db, &models.RedirectionHost{}, func(tx *gorm.DB) error {
		if checkErr := s.checkHostWrite(tx, host, host.ID, admin); checkErr != nil {
			return checkErr
		}
		stored, readErr := readRedirectionHost(tx, host.ID)
		if errors.Is(readErr, gorm.ErrRecordNotFound) {
			return nil // a row that is gone matches nothing, as UpdateAs always did
		}
		if readErr != nil {
			return readErr
		}
		before = stored
		// Use Updates+Select("*") to handle nullable foreign keys properly,
		// mirroring ProxyHostService.Update.
		if updErr := tx.Model(&models.RedirectionHost{}).
			Where("id = ?", host.ID).
			Select("*").
			Updates(host).Error; updErr != nil {
			return updErr
		}
		left, leftErr := readRedirectionHost(tx, host.ID)
		if leftErr != nil {
			return leftErr
		}
		written = left
		return nil
	})
	if err != nil {
		return models.RedirectionHost{}, models.RedirectionHost{}, err
	}
	return before, written, nil
}

// RestoreUpdated puts snap back while the stored row still holds what the refused update wrote (written).
// Otherwise it keeps the newer state and returns ErrRestoreSuperseded.
func (s *RedirectionHostService) RestoreUpdated(snap, written models.RedirectionHost) error {
	return RestoreRowIfUnchanged(s.db, snap.ID, snap, written)
}

// RemoveCreated deletes the host while it still holds what the refused create wrote (written).
func (s *RedirectionHostService) RemoveCreated(written models.RedirectionHost) error {
	return RemoveRowIfUnchanged(s.db, written.ID, written)
}

// ReinsertDeleted puts a deleted redirection host back with its original id. It is skipped, with
// ErrRestoreSuperseded, when a host with the same id or UUID exists or a domain of the host is now claimed.
func (s *RedirectionHostService) ReinsertDeleted(snap models.RedirectionHost) error {
	return ReinsertRow(s.db, fmt.Sprintf("redirection host %d", snap.ID), snap, func(tx *gorm.DB, host *models.RedirectionHost) error {
		var taken int64
		if err := tx.Model(&models.RedirectionHost{}).
			Where("id = ? OR uuid = ?", host.ID, host.UUID).
			Count(&taken).Error; err != nil {
			return fmt.Errorf("check redirection host %d: %w", host.ID, err)
		}
		if taken > 0 {
			return fmt.Errorf("%w: the host exists again", ErrRestoreSuperseded)
		}
		if err := checkSameTableDomainConflict(tx, host.DomainNames, &models.RedirectionHost{}, 0); err != nil {
			return fmt.Errorf("%w: %w", ErrRestoreSuperseded, err)
		}
		if err := checkCrossTableDomainConflict(tx, host.DomainNames, &models.ProxyHost{}); err != nil {
			return fmt.Errorf("%w: %w", ErrRestoreSuperseded, err)
		}
		if err := clearMissingRedirectionReferences(tx, host); err != nil {
			return fmt.Errorf("clear references of redirection host %d: %w", host.ID, err)
		}
		return nil
	})
}

// clearMissingRedirectionReferences clears the certificate and DNS provider references of host whose parent row is
// gone, so the restored host can be saved.
func clearMissingRedirectionReferences(tx *gorm.DB, host *models.RedirectionHost) error {
	refs := map[string]any{
		"certificate_id":    host.CertificateID,
		"dns_provider_id":   host.DNSProviderID,
		"use_dns_challenge": host.UseDNSChallenge,
	}
	cleared, err := database.ClearMissingReferences(tx, database.TableRedirectionHosts, refs)
	if err != nil {
		return err
	}
	if len(cleared) == 0 {
		return nil
	}
	host.CertificateID = optionalID(refs["certificate_id"])
	host.DNSProviderID = optionalID(refs["dns_provider_id"])
	host.UseDNSChallenge, _ = refs["use_dns_challenge"].(bool)
	logClearedReferences(host.UUID, cleared)
	return nil
}
