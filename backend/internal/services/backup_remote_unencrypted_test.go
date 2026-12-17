package services

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/crypto/cryptotest"
	"github.com/styxworks/charon/backend/internal/models"
)

const s3TLSRequiredText = `Turn on "Use SSL", or turn on "Allow unencrypted connection" for this destination.`

// seedS3Target inserts an S3 target row with the given raw config JSON, bypassing
// validation so the test can model a target saved before the TLS rule.
func seedS3Target(t *testing.T, db *gorm.DB, name, configJSON string) *models.RemoteStorageTarget {
	t.Helper()
	target := &models.RemoteStorageTarget{
		UUID:           uuid.NewString(),
		Name:           name,
		Type:           "s3",
		Enabled:        true,
		ConfigJSON:     configJSON,
		LastTestStatus: "never",
	}
	require.NoError(t, db.Create(target).Error)
	return target
}

func storedConfigMap(t *testing.T, db *gorm.DB, uuidStr string) map[string]any {
	t.Helper()
	var stored models.RemoteStorageTarget
	require.NoError(t, db.Where("uuid = ?", uuidStr).First(&stored).Error)
	var decoded map[string]any
	require.NoError(t, json.Unmarshal([]byte(stored.ConfigJSON), &decoded))
	return decoded
}

func TestValidateRemoteTargetConfig_S3_TLSOffWithoutOptInRefused(t *testing.T) {
	err := validateRemoteTargetConfig("s3", RemoteTargetConfig{Endpoint: "203.0.113.10:9000", Bucket: "backups"})
	require.ErrorIs(t, err, ErrS3TLSRequired)
	assert.Equal(t, s3TLSRequiredText, err.Error())
}

func TestValidateRemoteTargetConfig_S3_TLSOffWithOptInAccepted(t *testing.T) {
	err := validateRemoteTargetConfig("s3", RemoteTargetConfig{
		Endpoint: "203.0.113.10:9000", Bucket: "backups", AllowUnencrypted: true,
	})
	require.NoError(t, err)
}

func TestValidateRemoteTargetConfig_S3_TLSOnAcceptedWithoutOptIn(t *testing.T) {
	err := validateRemoteTargetConfig("s3", RemoteTargetConfig{
		Endpoint: "203.0.113.10:9000", Bucket: "backups", UseSSL: true,
	})
	require.NoError(t, err)
}

func TestBackupRemoteService_Create_S3TLSOffWithoutOptIn_StoresNothing(t *testing.T) {
	db := newRemoteServiceTestDB(t)
	svc := NewBackupRemoteService(db, cryptotest.SingleKey(newRemoteServiceCoverageEncryption(t)), t.TempDir())

	_, err := svc.Create("Plain S3", "s3", true,
		RemoteTargetConfig{Endpoint: "203.0.113.10:9000", Bucket: "backups"},
		RemoteTargetSecrets{AccessKeyID: "id", SecretAccessKey: "secret"})
	require.ErrorIs(t, err, ErrS3TLSRequired)

	var count int64
	require.NoError(t, db.Model(&models.RemoteStorageTarget{}).Count(&count).Error)
	assert.Zero(t, count)
}

func TestBackupRemoteService_Create_S3TLSOffWithOptInIsSaved(t *testing.T) {
	db := newRemoteServiceTestDB(t)
	svc := NewBackupRemoteService(db, cryptotest.SingleKey(newRemoteServiceCoverageEncryption(t)), t.TempDir())

	target, err := svc.Create("Opted-in S3", "s3", true,
		RemoteTargetConfig{Endpoint: "203.0.113.10:9000", Bucket: "backups", AllowUnencrypted: true},
		RemoteTargetSecrets{AccessKeyID: "id", SecretAccessKey: "secret"})
	require.NoError(t, err)

	decoded := storedConfigMap(t, db, target.UUID)
	assert.Equal(t, true, decoded["allow_unencrypted"])
	assert.NotContains(t, decoded, "use_ssl")
}

func TestBackupRemoteService_Update_S3TLSTurnedOffWithoutOptInRefused(t *testing.T) {
	db := newRemoteServiceTestDB(t)
	svc := NewBackupRemoteService(db, cryptotest.SingleKey(newRemoteServiceCoverageEncryption(t)), t.TempDir())
	target, err := svc.Create("Secure S3", "s3", true,
		RemoteTargetConfig{Endpoint: "203.0.113.10:9000", Bucket: "backups", UseSSL: true},
		RemoteTargetSecrets{AccessKeyID: "id", SecretAccessKey: "secret"})
	require.NoError(t, err)

	_, err = svc.Update(target.UUID, nil, nil,
		&RemoteTargetConfig{Endpoint: "203.0.113.10:9000", Bucket: "backups"}, nil)
	require.ErrorIs(t, err, ErrS3TLSRequired)

	stored, err := svc.Get(target.UUID)
	require.NoError(t, err)
	assert.Contains(t, stored.ConfigJSON, `"use_ssl":true`, "the refused update leaves the stored config unchanged")
}

func TestMarkExistingUnencryptedTargets_S3FlagsTLSOffAndKeepsOtherTargets(t *testing.T) {
	db := newRemoteServiceTestDB(t)
	svc := NewBackupRemoteService(db, cryptotest.SingleKey(newRemoteServiceCoverageEncryption(t)), t.TempDir())
	absent := seedS3Target(t, db, "absent", `{"endpoint":"203.0.113.10:9000","bucket":"b","future_key":"kept"}`)
	off := seedS3Target(t, db, "off", `{"endpoint":"203.0.113.10:9000","bucket":"b","use_ssl":false}`)
	on := seedS3Target(t, db, "on", `{"endpoint":"203.0.113.10:9000","bucket":"b","use_ssl":true}`)
	onJSON := on.ConfigJSON

	// Make updated_at observable on a flagged target.
	past := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	require.NoError(t, db.Model(&models.RemoteStorageTarget{}).Where("uuid = ?", absent.UUID).
		UpdateColumn("updated_at", past).Error)

	count, err := svc.MarkExistingUnencryptedTargets(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 2, count)

	decoded := storedConfigMap(t, db, absent.UUID)
	assert.Equal(t, true, decoded["allow_unencrypted"])
	assert.Equal(t, "kept", decoded["future_key"], "unknown config keys must survive the backfill")
	assert.Equal(t, true, storedConfigMap(t, db, off.UUID)["allow_unencrypted"])

	var stored models.RemoteStorageTarget
	require.NoError(t, db.Where("uuid = ?", absent.UUID).First(&stored).Error)
	assert.True(t, stored.UpdatedAt.Equal(past), "updated_at must not change")

	var untouched models.RemoteStorageTarget
	require.NoError(t, db.Where("uuid = ?", on.UUID).First(&untouched).Error)
	assert.Equal(t, onJSON, untouched.ConfigJSON, "a target with TLS on is not changed")
}

func TestMarkExistingUnencryptedTargets_S3IsIdempotent(t *testing.T) {
	db := newRemoteServiceTestDB(t)
	svc := NewBackupRemoteService(db, cryptotest.SingleKey(newRemoteServiceCoverageEncryption(t)), t.TempDir())
	seedS3Target(t, db, "legacy", `{"endpoint":"203.0.113.10:9000","bucket":"b"}`)

	first, err := svc.MarkExistingUnencryptedTargets(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 1, first)

	second, err := svc.MarkExistingUnencryptedTargets(context.Background())
	require.NoError(t, err)
	assert.Zero(t, second, "a target already flagged must not be rewritten")
}

func TestBackupRemoteService_Rehydrate_BackfillsS3AfterRestore(t *testing.T) {
	db := newRemoteServiceTestDB(t)
	svc := NewBackupRemoteService(db, cryptotest.SingleKey(newRemoteServiceCoverageEncryption(t)), t.TempDir())
	target := seedS3Target(t, db, "restored", `{"endpoint":"203.0.113.10:9000","bucket":"b"}`)

	require.NoError(t, svc.Rehydrate(context.Background()))

	assert.Equal(t, true, storedConfigMap(t, db, target.UUID)["allow_unencrypted"])
}

func TestFlagUnencryptedTargetConfig_TableDriven(t *testing.T) {
	tests := []struct {
		name        string
		targetType  string
		raw         string
		wantChanged bool
		wantFlag    any
	}{
		{name: "s3 without use_ssl is flagged", targetType: "s3", raw: `{"endpoint":"e","bucket":"b"}`, wantChanged: true, wantFlag: true},
		{name: "s3 with use_ssl false is flagged", targetType: "s3", raw: `{"use_ssl":false}`, wantChanged: true, wantFlag: true},
		{name: "s3 with use_ssl true is left alone", targetType: "s3", raw: `{"use_ssl":true}`},
		{name: "s3 already flagged is left alone", targetType: "s3", raw: `{"use_ssl":false,"allow_unencrypted":true}`},
		{name: "s3 flag set to false is set true", targetType: "s3", raw: `{"use_ssl":false,"allow_unencrypted":false}`, wantChanged: true, wantFlag: true},
		{name: "webdav http is flagged", targetType: "webdav", raw: `{"webdav":{"url":"http://203.0.113.10/dav/"}}`, wantChanged: true, wantFlag: true},
		{name: "webdav https is left alone", targetType: "webdav", raw: `{"webdav":{"url":"https://203.0.113.10/dav/"}}`},
		{name: "other types are left alone", targetType: "sftp", raw: `{"host":"203.0.113.10"}`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			updated, changed, err := flagUnencryptedTargetConfig(tt.targetType, tt.raw)
			require.NoError(t, err)
			assert.Equal(t, tt.wantChanged, changed)
			if !changed {
				assert.Equal(t, tt.raw, updated, "an unchanged config is returned as stored")
				return
			}
			var decoded map[string]any
			require.NoError(t, json.Unmarshal([]byte(updated), &decoded))
			if tt.targetType == "webdav" {
				dav, ok := decoded["webdav"].(map[string]any)
				require.True(t, ok)
				assert.Equal(t, tt.wantFlag, dav["allow_insecure_http"])
				return
			}
			assert.Equal(t, tt.wantFlag, decoded["allow_unencrypted"])
		})
	}
}

func TestFlagUnencryptedTargetConfig_UnreadableJSONIsReported(t *testing.T) {
	_, changed, err := flagUnencryptedTargetConfig("s3", `not json`)
	require.Error(t, err)
	assert.False(t, changed)
}
