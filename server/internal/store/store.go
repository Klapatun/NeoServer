package store

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"neolibrary/internal/model"
)

var ErrNotFound = errors.New("not found")

type Store struct {
	pool *pgxpool.Pool
}

func Connect(ctx context.Context, databaseURL string) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, err
	}
	if cfg.ConnConfig.RuntimeParams == nil {
		cfg.ConnConfig.RuntimeParams = map[string]string{}
	}
	cfg.ConnConfig.RuntimeParams["application_name"] = "neolibrary"
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		return nil, err
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	return pool, nil
}

func New(pool *pgxpool.Pool) *Store {
	return &Store{pool: pool}
}

type queryer interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

const workColumns = `id, remote_id, revision, deleted, title, author, publisher, description, series, last_read`

func (s *Store) List(ctx context.Context, since int64) ([]model.Work, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{
		IsoLevel:   pgx.RepeatableRead,
		AccessMode: pgx.ReadOnly,
	})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	rows, err := tx.Query(ctx, `
		SELECT `+workColumns+`
		FROM works
		WHERE revision > $1
		ORDER BY revision ASC
	`, since)
	if err != nil {
		return nil, err
	}
	works, err := collectWorks(rows)
	if err != nil {
		return nil, err
	}
	if err := attachChildren(ctx, tx, works); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return works, nil
}

func (s *Store) Run(ctx context.Context, fn func(*Tx) error) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := fn(&Tx{tx: tx}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Store) ObjectKey(ctx context.Context, remoteKey string) (string, error) {
	var key string
	err := s.pool.QueryRow(ctx, `SELECT object_key FROM editions WHERE remote_key = $1`, remoteKey).Scan(&key)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	return key, err
}

func (s *Store) HashUsed(ctx context.Context, hash string) (bool, error) {
	var used bool
	err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM editions WHERE content_hash = $1)`, hash).Scan(&used)
	return used, err
}

func collectWorks(rows pgx.Rows) ([]model.Work, error) {
	defer rows.Close()
	works := []model.Work{}
	for rows.Next() {
		w, err := scanWork(rows)
		if err != nil {
			return nil, err
		}
		works = append(works, w)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return works, nil
}

func scanWork(row pgx.Row) (model.Work, error) {
	var w model.Work
	var deleted int16
	err := row.Scan(
		&w.ID,
		&w.RemoteID,
		&w.Revision,
		&deleted,
		&w.Title,
		&w.Author,
		&w.Publisher,
		&w.Description,
		&w.Series,
		&w.LastRead,
	)
	if err != nil {
		return model.Work{}, err
	}
	w.Deleted = deleted != 0
	w.Genres = []string{}
	w.Editions = []model.Edition{}
	return w, nil
}

func attachChildren(ctx context.Context, q queryer, works []model.Work) error {
	if len(works) == 0 {
		return nil
	}
	ids := make([]int64, len(works))
	pos := make(map[int64]int, len(works))
	for i := range works {
		ids[i] = works[i].ID
		pos[works[i].ID] = i
	}

	grows, err := q.Query(ctx, `
		SELECT work_id, name
		FROM work_genres
		WHERE work_id = ANY($1::bigint[])
		ORDER BY work_id, "position"
	`, ids)
	if err != nil {
		return err
	}
	defer grows.Close()
	for grows.Next() {
		var workID int64
		var name string
		if err := grows.Scan(&workID, &name); err != nil {
			return err
		}
		if i, ok := pos[workID]; ok {
			works[i].Genres = append(works[i].Genres, name)
		}
	}
	if err := grows.Err(); err != nil {
		return err
	}
	grows.Close()

	erows, err := q.Query(ctx, `
		SELECT work_id, format, remote_key, size_bytes, content_hash
		FROM editions
		WHERE work_id = ANY($1::bigint[])
		ORDER BY id
	`, ids)
	if err != nil {
		return err
	}
	defer erows.Close()
	for erows.Next() {
		var workID int64
		var ed model.Edition
		if err := erows.Scan(&workID, &ed.Format, &ed.RemoteKey, &ed.SizeBytes, &ed.ContentHash); err != nil {
			return err
		}
		if i, ok := pos[workID]; ok {
			works[i].Editions = append(works[i].Editions, ed)
		}
	}
	return erows.Err()
}
