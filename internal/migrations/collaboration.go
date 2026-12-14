package migrations

import (
	"github.com/abhinavxd/libredesk/internal/calls"
	"github.com/abhinavxd/libredesk/internal/chat"
	"github.com/jmoiron/sqlx"
	"github.com/knadh/koanf/v2"
	"github.com/knadh/stuffbin"
)

// Collaboration is additive. Both statements are also included in new installs.
func Collaboration(db *sqlx.DB, _ stuffbin.FileSystem, _ *koanf.Koanf) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, schema := range []string{chat.Schema, calls.Schema} {
		if _, err = tx.Exec(schema); err != nil {
			return err
		}
	}
	return tx.Commit()
}
