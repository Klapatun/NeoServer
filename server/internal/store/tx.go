package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"neolibrary/internal/model"
)

type Tx struct {
	tx pgx.Tx
}

func (t *Tx) Lock(ctx context.Context, remoteID string) (model.Work, error) {
	row := t.tx.QueryRow(ctx, `
		SELECT `+workColumns+`
		FROM works
		WHERE remote_id = $1
		FOR UPDATE
	`, remoteID)
	w, err := scanWork(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return model.Work{}, ErrNotFound
	}
	return w, err
}

func (t *Tx) Load(ctx context.Context, remoteID string) (model.Work, error) {
	row := t.tx.QueryRow(ctx, `
		SELECT `+workColumns+`
		FROM works
		WHERE remote_id = $1
	`, remoteID)
	w, err := scanWork(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return model.Work{}, ErrNotFound
	}
	if err != nil {
		return model.Work{}, err
	}
	works := []model.Work{w}
	if err := attachChildren(ctx, t.tx, works); err != nil {
		return model.Work{}, err
	}
	return works[0], nil
}

func (t *Tx) Bump(ctx context.Context) (int64, error) {
	var rev int64
	err := t.tx.QueryRow(ctx, `
		UPDATE revision_seq SET value = value + 1 WHERE id = 1 RETURNING value
	`).Scan(&rev)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, errors.New("revision_seq is empty")
	}
	return rev, err
}

func (t *Tx) UpdateTexts(ctx context.Context, id int64, revision int64, fields map[string]*string) error {
	allowed := map[string]struct{}{
		"title":       {},
		"author":      {},
		"publisher":   {},
		"description": {},
		"series":      {},
	}
	q := "UPDATE works SET revision = $1"
	args := []any{revision}
	for col, val := range fields {
		if _, ok := allowed[col]; !ok {
			return fmt.Errorf("unknown column %s", col)
		}
		args = append(args, val)
		q += fmt.Sprintf(", %s = $%d", col, len(args))
	}
	args = append(args, id)
	q += fmt.Sprintf(" WHERE id = $%d", len(args))
	_, err := t.tx.Exec(ctx, q, args...)
	return err
}

func (t *Tx) ReplaceGenres(ctx context.Context, workID int64, genres []string) error {
	if _, err := t.tx.Exec(ctx, `DELETE FROM work_genres WHERE work_id = $1`, workID); err != nil {
		return err
	}
	for i, name := range genres {
		if _, err := t.tx.Exec(ctx, `
			INSERT INTO work_genres (work_id, "position", name) VALUES ($1, $2, $3)
		`, workID, i, name); err != nil {
			return err
		}
	}
	return nil
}

func (t *Tx) SetLastRead(ctx context.Context, id int64, revision int64, lastRead int64) error {
	_, err := t.tx.Exec(ctx, `
		UPDATE works SET last_read = $1, revision = $2 WHERE id = $3
	`, lastRead, revision, id)
	return err
}

func (t *Tx) SetDeleted(ctx context.Context, id int64, revision int64) error {
	_, err := t.tx.Exec(ctx, `
		UPDATE works SET deleted = 1, revision = $1 WHERE id = $2
	`, revision, id)
	return err
}

func (t *Tx) FindEdition(ctx context.Context, workID int64, formatName string) (EditionRow, bool, error) {
	return findEdition(ctx, t.tx, workID, formatName)
}

// LockHashFormat — первый оператор пишущей транзакции POST /works и AddEdition.
func (t *Tx) LockHashFormat(ctx context.Context, hash, formatName string) error {
	rows, err := t.tx.Query(ctx, `
		SELECT pg_advisory_xact_lock(hashtextextended($1 || chr(31) || $2, 0))
	`, hash, formatName)
	if err != nil {
		return err
	}
	rows.Close()
	return rows.Err()
}

// LockCandidates блокирует найденные произведения и перечитывает их.
// Второй запрос видит коммит, который прошёл, пока первый ждал FOR UPDATE.
func (t *Tx) LockCandidates(ctx context.Context, hash, formatName string) ([]Candidate, error) {
	if _, err := listCandidates(ctx, t.tx, hash, formatName, true); err != nil {
		return nil, err
	}
	return listCandidates(ctx, t.tx, hash, formatName, false)
}

func (t *Tx) ListCandidates(ctx context.Context, hash, formatName string) ([]Candidate, error) {
	return listCandidates(ctx, t.tx, hash, formatName, false)
}

func (t *Tx) Undelete(ctx context.Context, id int64, revision int64) error {
	_, err := t.tx.Exec(ctx, `
		UPDATE works SET deleted = 0, revision = $1 WHERE id = $2
	`, revision, id)
	return err
}

func (t *Tx) RestoreEdition(ctx context.Context, editionID int64, ext, objectKey string) error {
	_, err := t.tx.Exec(ctx, `
		UPDATE editions
		SET remote_key = 'e' || nextval('editions_id_seq')::text || $2,
			object_key = $3
		WHERE id = $1
	`, editionID, ext, objectKey)
	return err
}

func (t *Tx) EditionObjectKeys(ctx context.Context, workID int64) ([]string, error) {
	rows, err := t.tx.Query(ctx, `
		SELECT object_key FROM editions
		WHERE work_id = $1 AND object_key IS NOT NULL
	`, workID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	keys := []string{}
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return nil, err
		}
		if key != "" {
			keys = append(keys, key)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return keys, nil
}

func (t *Tx) ClearEditionKeys(ctx context.Context, workID int64) error {
	_, err := t.tx.Exec(ctx, `
		UPDATE editions SET remote_key = NULL, object_key = NULL WHERE work_id = $1
	`, workID)
	return err
}

func (t *Tx) InsertWork(ctx context.Context, revision int64, title, author, publisher, description, series *string) (int64, string, error) {
	var id int64
	var remoteID string
	err := t.tx.QueryRow(ctx, `
		WITH nid AS (SELECT nextval('works_id_seq') AS id)
		INSERT INTO works (
			id, remote_id, title, author, publisher, description, series, last_read, deleted, revision
		)
		SELECT id, gen_random_uuid()::text, $1, $2, $3, $4, $5, NULL, 0, $6
		FROM nid
		RETURNING id, remote_id
	`, title, author, publisher, description, series, revision).Scan(&id, &remoteID)
	return id, remoteID, err
}

func (t *Tx) InsertEdition(ctx context.Context, workID int64, formatName, ext string, size int64, hash, objectKey string) error {
	_, err := t.tx.Exec(ctx, `
		WITH nid AS (SELECT nextval('editions_id_seq') AS id)
		INSERT INTO editions (
			id, work_id, format, remote_key, size_bytes, content_hash, object_key
		)
		SELECT id, $1, $2, 'e' || id::text || $3, $4, $5, $6
		FROM nid
	`, workID, formatName, ext, size, hash, objectKey)
	return err
}
