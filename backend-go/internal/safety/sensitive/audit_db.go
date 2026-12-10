package sensitive

import (
	"context"
	"database/sql"
	"fmt"
	"sync"

	"insistanan/api-proxy/internal/storage/sqlitedb"
)

// auditDB lets each store close its own handle without closing a borrowed connection.
type auditDB struct {
	db        *sql.DB
	mu        sync.RWMutex
	closed    bool
	closeOnce sync.Once
	ownsDB    bool
}

func (a *auditDB) close() (err error) {
	a.closeOnce.Do(func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		a.closed = true
		if a.ownsDB {
			err = a.db.Close()
		}
	})
	return err
}

func (a *auditDB) isOpen() bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.db != nil && !a.closed
}

type auditTextField struct{ name, failure string }

func (a *auditDB) ensureTextFields(table string, fields ...auditTextField) error {
	for _, field := range fields {
		if _, err := sqlitedb.EnsureColumn(context.Background(), a.db, table, field.name, "TEXT NOT NULL DEFAULT ''"); err != nil {
			return fmt.Errorf("%s: %w", field.failure, err)
		}
	}
	return nil
}

func (a *auditDB) initStatements(failure string, statements ...string) error {
	for _, statement := range statements {
		if _, err := a.db.Exec(statement); err != nil {
			return fmt.Errorf("%s: %w", failure, err)
		}
	}
	return nil
}
