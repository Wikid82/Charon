package services

import (
	"errors"
	"fmt"
	"reflect"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Generic single-row compare-and-restore. A write that the proxy refuses is put back only while the stored row still
// holds the value the refused write left (written); a newer change made since is kept and ErrRestoreSuperseded is
// returned. Every helper runs inside WithWriteLock on the row's table.

// readRow reads the stored row with id through tx, without preloads.
func readRow[T any](tx *gorm.DB, id uint) (T, error) {
	var row T
	if err := tx.Where("id = ?", id).First(&row).Error; err != nil {
		return row, fmt.Errorf("read row %d: %w", id, err)
	}
	return row, nil
}

// storedRowState returns the comparable stored state of a row: the CreatedAt and UpdatedAt fields, when the struct
// has them, are cleared. Two rows with the same stored state hold the same values.
func storedRowState[T any](row T) T {
	value := reflect.ValueOf(&row).Elem()
	if value.Kind() != reflect.Struct {
		return row
	}
	timeType := reflect.TypeOf(time.Time{})
	for _, name := range []string{"CreatedAt", "UpdatedAt"} {
		field := value.FieldByName(name)
		if field.IsValid() && field.CanSet() && field.Type() == timeType {
			field.Set(reflect.Zero(timeType))
		}
	}
	return row
}

// UpdateRowAsSnapshot runs write on the row with id and returns the stored row it replaced (before) and the stored
// row it left (written), both read in the same write-locked transaction as the write.
func UpdateRowAsSnapshot[T any](db *gorm.DB, id uint, write func(tx *gorm.DB) error) (before, written T, err error) {
	err = WithWriteLock(db, new(T), func(tx *gorm.DB) error {
		stored, readErr := readRow[T](tx, id)
		if readErr != nil {
			return readErr
		}
		before = stored
		if writeErr := write(tx); writeErr != nil {
			return writeErr
		}
		left, leftErr := readRow[T](tx, id)
		if leftErr != nil {
			return leftErr
		}
		written = left
		return nil
	})
	if err != nil {
		var zero T
		return zero, zero, err
	}
	return before, written, nil
}

// CreateRowAsSnapshot runs create inside a write-locked transaction and returns the stored row it created. create
// returns the id of the new row.
func CreateRowAsSnapshot[T any](db *gorm.DB, create func(tx *gorm.DB) (uint, error)) (written T, err error) {
	err = WithWriteLock(db, new(T), func(tx *gorm.DB) error {
		id, createErr := create(tx)
		if createErr != nil {
			return createErr
		}
		row, readErr := readRow[T](tx, id)
		if readErr != nil {
			return readErr
		}
		written = row
		return nil
	})
	if err != nil {
		var zero T
		return zero, err
	}
	return written, nil
}

// DeleteRowAsSnapshot deletes the row matching query (for example "id = ?" or "uuid = ?") and returns the stored row
// it removed (before). The lookup, check and delete run in one write-locked transaction; check's error is returned
// unchanged and keeps the row.
func DeleteRowAsSnapshot[T any](db *gorm.DB, query string, arg any, check func(tx *gorm.DB, row T) error) (before T, err error) {
	err = WithWriteLock(db, new(T), func(tx *gorm.DB) error {
		var stored T
		if readErr := tx.Where(query, arg).First(&stored).Error; readErr != nil {
			return fmt.Errorf("read row for delete: %w", readErr)
		}
		if checkErr := check(tx, stored); checkErr != nil {
			return checkErr
		}
		before = stored
		return tx.Delete(&stored).Error
	})
	if err != nil {
		var zero T
		return zero, err
	}
	return before, nil
}

// RestoreRowIfUnchanged writes before back over the row with id while the stored row still holds written. Otherwise
// it keeps the newer state and returns ErrRestoreSuperseded.
func RestoreRowIfUnchanged[T any](db *gorm.DB, id uint, before, written T) error {
	return WithWriteLock(db, new(T), func(tx *gorm.DB) error {
		current, err := readRow[T](tx, id)
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(storedRowState(current), storedRowState(written)) {
			return ErrRestoreSuperseded
		}
		return tx.Model(new(T)).
			Where("id = ?", id).
			Select("*").
			Omit(clause.Associations).
			Updates(&before).Error
	})
}

// RemoveRowIfUnchanged deletes the row with id while it still holds written (the state a refused create stored).
// A row that is gone or edited since is kept and ErrRestoreSuperseded is returned.
func RemoveRowIfUnchanged[T any](db *gorm.DB, id uint, written T) error {
	return WithWriteLock(db, new(T), func(tx *gorm.DB) error {
		current, err := readRow[T](tx, id)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrRestoreSuperseded
		}
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(storedRowState(current), storedRowState(written)) {
			return ErrRestoreSuperseded
		}
		return tx.Delete(new(T), id).Error
	})
}

// ReinsertRow puts a deleted row back with its original id and stored values. check runs first in the same
// write-locked transaction and may adjust the row (for example clear references to rows that no longer exist). It
// returns an error wrapping ErrRestoreSuperseded when the row must not come back. label names the row in the insert
// error, for example "redirection host 3".
func ReinsertRow[T any](db *gorm.DB, label string, before T, check func(tx *gorm.DB, row *T) error) error {
	return WithWriteLock(db, new(T), func(tx *gorm.DB) error {
		row := before
		if err := check(tx, &row); err != nil {
			return err
		}
		if err := insertKeepingValues(tx, &row); err != nil {
			return fmt.Errorf("re-insert %s: %w", label, err)
		}
		return nil
	})
}
