package services

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestSaveSMTPConfig_SealFailureIsReported(t *testing.T) {
	db := setupMailTestDB(t)
	svc := NewMailService(db, WithMailSecretCipher(failingCipher{}))

	err := svc.SaveSMTPConfig(&SMTPConfig{Host: "smtp.example.test", Port: 587, Password: "smtp-secret"})
	require.Error(t, err)
	_, present := smtpSettingValue(t, db, SettingKeySMTPPasswordEnc)
	assert.False(t, present, "nothing is written when the password cannot be sealed")
}

func TestSaveSMTPConfig_WriteFailureIsReported(t *testing.T) {
	cases := []struct {
		name    string
		prepare func(t *testing.T, db *gorm.DB, svc *MailService)
	}{
		{name: "settings row created", prepare: func(t *testing.T, db *gorm.DB, _ *MailService) {
			rejectWrites(t, db, "settings", "INSERT")
		}},
		{name: "settings row updated", prepare: func(t *testing.T, db *gorm.DB, svc *MailService) {
			require.NoError(t, svc.SaveSMTPConfig(&SMTPConfig{Host: "smtp.example.test", Port: 587, Password: "first"}))
			rejectWrites(t, db, "settings", "UPDATE")
		}},
		{name: "password row written", prepare: func(t *testing.T, db *gorm.DB, _ *MailService) {
			require.NoError(t, db.Exec("CREATE TRIGGER reject_password BEFORE INSERT ON settings WHEN NEW.key = '"+
				SettingKeySMTPPasswordEnc+"' BEGIN SELECT RAISE(ABORT, 'write rejected'); END").Error)
		}},
		{name: "other password row removed", prepare: func(t *testing.T, db *gorm.DB, _ *MailService) {
			require.NoError(t, NewMailService(db).SaveSMTPConfig(&SMTPConfig{Host: "smtp.example.test", Port: 587, Password: "as-entered"}))
			rejectWrites(t, db, "settings", "DELETE")
		}},
		{name: "settings table missing", prepare: func(t *testing.T, db *gorm.DB, _ *MailService) {
			require.NoError(t, db.Exec("DROP TABLE settings").Error)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := setupMailTestDB(t)
			svc := NewMailService(db, WithMailSecretCipher(storedSecretCipher(t)))
			tc.prepare(t, db, svc)

			err := svc.SaveSMTPConfig(&SMTPConfig{Host: "smtp.example.test", Port: 587, Password: "smtp-secret"})
			assert.Error(t, err)
		})
	}
}
