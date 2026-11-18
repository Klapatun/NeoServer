package migrations

import (
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/golang-migrate/migrate/v4"
	"github.com/golang-migrate/migrate/v4/database/postgres"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	_ "github.com/jackc/pgx/v5/stdlib"
)

// Up применяет SQL-файлы из этого каталога.
// Соединение миграций идёт простым протоколом PostgreSQL: в одном файле несколько операторов.
func Up(databaseURL string) error {
	db, err := sql.Open("pgx", migrationURL(databaseURL))
	if err != nil {
		return fmt.Errorf("migrate: %w", err)
	}

	driver, err := postgres.WithInstance(db, &postgres.Config{})
	if err != nil {
		db.Close()
		return fmt.Errorf("migrate: %w", err)
	}
	src, err := iofs.New(FS, ".")
	if err != nil {
		db.Close()
		return fmt.Errorf("migrate: %w", err)
	}
	m, err := migrate.NewWithInstance("iofs", src, "postgres", driver)
	if err != nil {
		db.Close()
		return fmt.Errorf("migrate: %w", err)
	}
	err = m.Up()
	srcErr, dbErr := m.Close()
	if err != nil && !errors.Is(err, migrate.ErrNoChange) {
		return fmt.Errorf("migrate: %w", err)
	}
	if srcErr != nil {
		return fmt.Errorf("migrate: %w", srcErr)
	}
	if dbErr != nil {
		return fmt.Errorf("migrate: %w", dbErr)
	}
	return nil
}

func migrationURL(databaseURL string) string {
	if strings.Contains(databaseURL, "://") {
		u, err := url.Parse(databaseURL)
		if err != nil {
			return databaseURL
		}
		q := u.Query()
		q.Set("default_query_exec_mode", "simple_protocol")
		u.RawQuery = q.Encode()
		return u.String()
	}
	if strings.Contains(databaseURL, "default_query_exec_mode=") {
		return databaseURL
	}
	return databaseURL + " default_query_exec_mode=simple_protocol"
}
