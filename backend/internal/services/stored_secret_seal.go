package services

import (
	"context"
	"fmt"

	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/crypto"
	"github.com/styxworks/charon/backend/internal/database"
	"github.com/styxworks/charon/backend/internal/logger"
	"github.com/styxworks/charon/backend/internal/models"
)

// SealReport counts what SealStoredSecrets did.
type SealReport struct {
	ProviderTokens   int // notification provider tokens moved to the encrypted form
	SubscriptionAuth int // Web Push subscriber auth secrets moved to the encrypted form
	MailCredentials  int // SMTP password moved to the encrypted settings row
	KeptAsEntered    int // values left as entered because no encryption key is configured
	Unreadable       int // encrypted values no loaded key opens and no value as entered can replace
}

// SealStoredSecrets moves notification tokens, Web Push subscriber auth secrets and the SMTP
// password into their encrypted columns when a key is configured. It is data driven and
// idempotent: a value already sealed is left alone, so it runs at every start and after a restore.
// Without a key it changes nothing and reports the values kept as entered.
func SealStoredSecrets(ctx context.Context, db *gorm.DB, cipher crypto.VersionedCipher) (SealReport, error) {
	var report SealReport
	err := database.WithSecureDelete(db.WithContext(ctx), func(conn *gorm.DB) error {
		return database.WithWriteLock(conn, &models.NotificationProvider{}, func(locked *gorm.DB) error {
			// Each statement starts from a fresh chain, so the lock statement's Model does not reach the next query.
			tx := locked.Session(&gorm.Session{NewDB: true})
			if cipher == nil {
				return countKeptAsEntered(tx, &report)
			}
			if err := sealProviderTokens(tx, cipher, &report); err != nil {
				return err
			}
			if err := sealSubscriptionAuth(tx, cipher, &report); err != nil {
				return err
			}
			return sealSMTPPassword(tx, cipher, &report)
		})
	})
	if err != nil {
		return report, fmt.Errorf("seal stored secrets: %w", err)
	}
	logSealReport(report)
	return report, nil
}

// sealOutcome is what SealStoredSecrets does with one credential.
type sealOutcome int

const (
	sealNothing       sealOutcome = iota // nothing to write
	sealMoved                            // the value as entered is sealed into the encrypted form
	sealLegacyCleared                    // the encrypted form is readable; the value as entered is removed
	sealUnreadable                       // the encrypted form is unreadable and there is no value as entered
)

// planSeal decides the outcome for a credential stored as an encrypted value (with its key version)
// and a value as entered.
func planSeal(cipher crypto.VersionedCipher, encrypted string, version int, legacy string) sealOutcome {
	switch {
	case encrypted == "" && legacy == "":
		return sealNothing
	case encrypted == "":
		return sealMoved
	}
	if _, err := openValue(cipher, sealedValue{Cipher: encrypted, Version: version}); err == nil {
		if legacy == "" {
			return sealNothing
		}
		return sealLegacyCleared
	}
	if legacy == "" {
		return sealUnreadable
	}
	return sealMoved // the value as entered is the only readable copy
}

func sealProviderTokens(tx *gorm.DB, cipher crypto.VersionedCipher, report *SealReport) error {
	var providers []models.NotificationProvider
	if err := tx.Where("token <> '' OR token_enc <> ''").Find(&providers).Error; err != nil {
		return fmt.Errorf("load notification tokens: %w", err)
	}
	for _, p := range providers {
		switch planSeal(cipher, p.TokenEnc, p.TokenKeyVersion, p.LegacyToken) {
		case sealMoved:
			sealed, err := sealValue(cipher, p.LegacyToken)
			if err != nil {
				return err
			}
			if err := tx.Model(&models.NotificationProvider{}).
				Where("id = ? AND token = ?", p.ID, p.LegacyToken).
				UpdateColumns(map[string]any{"token_enc": sealed.Cipher, "token_key_version": sealed.Version, "token": ""}).Error; err != nil {
				return fmt.Errorf("seal notification token %s: %w", p.ID, err)
			}
			if p.TokenEnc != "" {
				logTwoFormsReplaced(p.ID)
			}
			report.ProviderTokens++
		case sealLegacyCleared:
			logTwoForms(p.ID)
			if err := tx.Model(&models.NotificationProvider{}).
				Where("id = ? AND token = ?", p.ID, p.LegacyToken).
				UpdateColumn("token", "").Error; err != nil {
				return fmt.Errorf("clear notification token %s: %w", p.ID, err)
			}
		case sealUnreadable:
			report.Unreadable++
			logUnreadableSecret("provider_id", p.ID)
		}
	}
	return nil
}

func sealSubscriptionAuth(tx *gorm.DB, cipher crypto.VersionedCipher, report *SealReport) error {
	var subscriptions []models.WebPushSubscription
	if err := tx.Where("auth <> '' OR auth_enc <> ''").Find(&subscriptions).Error; err != nil {
		return fmt.Errorf("load web push auth: %w", err)
	}
	for _, s := range subscriptions {
		switch planSeal(cipher, s.AuthEnc, s.SubscriptionKeyVersion, s.LegacyAuth) {
		case sealMoved:
			sealed, err := sealValue(cipher, s.LegacyAuth)
			if err != nil {
				return err
			}
			if err := tx.Model(&models.WebPushSubscription{}).
				Where("id = ? AND auth = ?", s.ID, s.LegacyAuth).
				UpdateColumns(map[string]any{"auth_enc": sealed.Cipher, "auth_key_version": sealed.Version, "auth": ""}).Error; err != nil {
				return fmt.Errorf("seal web push auth %s: %w", s.ID, err)
			}
			if s.AuthEnc != "" {
				logTwoFormsReplaced(s.ID)
			}
			report.SubscriptionAuth++
		case sealLegacyCleared:
			logTwoForms(s.ID)
			if err := tx.Model(&models.WebPushSubscription{}).
				Where("id = ? AND auth = ?", s.ID, s.LegacyAuth).
				UpdateColumn("auth", "").Error; err != nil {
				return fmt.Errorf("clear web push auth %s: %w", s.ID, err)
			}
		case sealUnreadable:
			report.Unreadable++
			logUnreadableSecret("subscription_id", s.ID)
		}
	}
	return nil
}

// sealSMTPPassword applies the same rules to the SMTP password. The encrypted row carries no key
// version, so the ciphertext is opened with every loaded key.
func sealSMTPPassword(tx *gorm.DB, cipher crypto.VersionedCipher, report *SealReport) error {
	var rows []models.Setting
	if err := tx.Where("key IN ?", []string{SettingKeySMTPPassword, SettingKeySMTPPasswordEnc}).Find(&rows).Error; err != nil {
		return fmt.Errorf("load SMTP password: %w", err)
	}
	var legacy, encrypted string
	for _, row := range rows {
		switch row.Key {
		case SettingKeySMTPPassword:
			legacy = row.Value
		case SettingKeySMTPPasswordEnc:
			encrypted = row.Value
		}
	}
	switch planSeal(cipher, encrypted, 0, legacy) {
	case sealMoved:
		sealed, err := sealValue(cipher, legacy)
		if err != nil {
			return err
		}
		if err := upsertSMTPSetting(tx, SettingKeySMTPPasswordEnc, sealed.Cipher); err != nil {
			return err
		}
		if err := tx.Where("key = ?", SettingKeySMTPPassword).Delete(&models.Setting{}).Error; err != nil {
			return fmt.Errorf("remove SMTP password as entered: %w", err)
		}
		report.MailCredentials++
	case sealLegacyCleared:
		logTwoForms("smtp_password")
		if err := tx.Where("key = ?", SettingKeySMTPPassword).Delete(&models.Setting{}).Error; err != nil {
			return fmt.Errorf("remove SMTP password as entered: %w", err)
		}
	case sealUnreadable:
		report.Unreadable++
		logUnreadableSecret("setting", SettingKeySMTPPasswordEnc)
	}
	return nil
}

// countKeptAsEntered counts the values that stay as entered when no key is configured.
func countKeptAsEntered(tx *gorm.DB, report *SealReport) error {
	var providers, subscriptions, smtp int64
	if err := tx.Model(&models.NotificationProvider{}).Where("token <> ''").Count(&providers).Error; err != nil {
		return fmt.Errorf("count notification tokens: %w", err)
	}
	if err := tx.Model(&models.WebPushSubscription{}).Where("auth <> ''").Count(&subscriptions).Error; err != nil {
		return fmt.Errorf("count web push auth: %w", err)
	}
	if err := tx.Model(&models.Setting{}).Where("key = ? AND value <> ''", SettingKeySMTPPassword).Count(&smtp).Error; err != nil {
		return fmt.Errorf("count SMTP password: %w", err)
	}
	report.KeptAsEntered = int(providers + subscriptions + smtp)
	return nil
}

func logSealReport(report SealReport) {
	moved := report.ProviderTokens + report.SubscriptionAuth + report.MailCredentials
	if moved > 0 {
		logger.Log().WithFields(map[string]any{
			"provider_tokens":   report.ProviderTokens,
			"subscription_auth": report.SubscriptionAuth,
			"smtp_password":     report.MailCredentials,
		}).Info("Stored notification and mail credentials moved to the encryption key")
	}
	if report.KeptAsEntered > 0 {
		logger.Log().WithField("count", report.KeptAsEntered).Warn(
			"Notification or mail credentials are stored without encryption; set CHARON_ENCRYPTION_KEY to encrypt them")
	}
}

func logTwoForms(id string) {
	logger.Log().WithField("id", id).Warn("Stored notification credential had two forms; kept the encrypted one")
}

func logTwoFormsReplaced(id string) {
	logger.Log().WithField("id", id).Warn("Stored notification credential could not be opened; sealed the value as entered over it")
}

func logUnreadableSecret(field, id string) {
	logger.Log().WithField(field, id).Warn("Stored credential could not be opened with any configured encryption key")
}
