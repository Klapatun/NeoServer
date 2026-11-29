package store

import (
	"context"
	"errors"
	"time"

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
	var key *string
	err := s.pool.QueryRow(ctx, `SELECT object_key FROM editions WHERE remote_key = $1`, remoteKey).Scan(&key)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	if key == nil || *key == "" {
		return "", ErrNotFound
	}
	return *key, nil
}

func (s *Store) ObjectKeyUsed(ctx context.Context, objectKey string) (bool, error) {
	return objectKeyUsed(ctx, s.pool, objectKey)
}

func objectKeyUsed(ctx context.Context, q queryer, objectKey string) (bool, error) {
	var used bool
	err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM editions WHERE object_key = $1)`, objectKey).Scan(&used)
	return used, err
}

// ObjectSession — соединение, на котором удерживается session-level замок object_key.
// Каталожная транзакция к этому моменту уже завершена.
type ObjectSession struct {
	conn *pgxpool.Conn
	key  string
}

// ObjectKeyUsed читает ссылку на том же соединении, что держит замок.
// Второй запрос к пулу здесь нельзя: все соединения могут быть заняты такими замками.
func (o *ObjectSession) ObjectKeyUsed(ctx context.Context) (bool, error) {
	return objectKeyUsed(ctx, o.conn, o.key)
}

// WithObjectKeyLock держит session-level advisory lock на object_key на время fn.
// Замок берётся после каталожной транзакции: пишущий путь под ним делает финальный Put,
// удаляющий — повторно читает ссылку и вызывает DeleteObject только если её нет.
// Транзакцию каталога на время S3 не открываем, иначе вместе с заливкой зависли бы
// замок хеша и FOR UPDATE. Seed 1 отделяет этот замок от pg_advisory_xact_lock по хешу и формату.
func (s *Store) WithObjectKeyLock(ctx context.Context, objectKey string, fn func(context.Context, *ObjectSession) error) error {
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	if err := advisoryLock(ctx, conn, objectKey); err != nil {
		// Отмена могла оставить замок на сессии. В пул такое соединение не возвращаем.
		discardConn(conn)
		return err
	}
	defer unlockObjectKey(conn, objectKey)
	return fn(ctx, &ObjectSession{conn: conn, key: objectKey})
}

func advisoryLock(ctx context.Context, conn *pgxpool.Conn, objectKey string) error {
	rows, err := conn.Query(ctx, `SELECT pg_advisory_lock(hashtextextended($1, 1))`, objectKey)
	if err != nil {
		return err
	}
	rows.Close()
	return rows.Err()
}

func unlockObjectKey(conn *pgxpool.Conn, objectKey string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rows, err := conn.Query(ctx, `SELECT pg_advisory_unlock(hashtextextended($1, 1))`, objectKey)
	if err != nil {
		discardConn(conn)
		return
	}
	rows.Close()
	if rows.Err() != nil {
		discardConn(conn)
		return
	}
	conn.Release()
}

func discardConn(conn *pgxpool.Conn) {
	conn.Conn().Close(context.Background())
	conn.Release()
}

// WorkHead — произведение без изданий и жанров, для предварительной сверки.
type WorkHead struct {
	ID       int64
	RemoteID string
	Title    *string
	Deleted  bool
}

// EditionRow — одно издание произведения.
type EditionRow struct {
	ID        int64
	Hash      string
	RemoteKey *string
}

// Candidate — издание, совпавшее по хешу и формату, вместе с названием произведения.
type Candidate struct {
	WorkID    int64
	EditionID int64
	RemoteID  string
	Title     *string
	RemoteKey *string
}

// EditionKey — пара, по которой ищутся кандидаты проверки.
type EditionKey struct {
	Hash   string
	Format string
}

func (s *Store) FindWork(ctx context.Context, remoteID string) (WorkHead, error) {
	var head WorkHead
	var deleted int16
	err := s.pool.QueryRow(ctx, `
		SELECT id, remote_id, title, deleted
		FROM works
		WHERE remote_id = $1
	`, remoteID).Scan(&head.ID, &head.RemoteID, &head.Title, &deleted)
	if errors.Is(err, pgx.ErrNoRows) {
		return WorkHead{}, ErrNotFound
	}
	if err != nil {
		return WorkHead{}, err
	}
	head.Deleted = deleted != 0
	return head, nil
}

func (s *Store) FindEdition(ctx context.Context, workID int64, formatName string) (EditionRow, bool, error) {
	return findEdition(ctx, s.pool, workID, formatName)
}

func (s *Store) ListCandidates(ctx context.Context, hash, formatName string) ([]Candidate, error) {
	return listCandidates(ctx, s.pool, hash, formatName, false)
}

// MatchEditions читает кандидатов в одной транзакции REPEATABLE READ только на чтение.
func (s *Store) MatchEditions(ctx context.Context, keys []EditionKey) ([][]Candidate, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{
		IsoLevel:   pgx.RepeatableRead,
		AccessMode: pgx.ReadOnly,
	})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	out := make([][]Candidate, len(keys))
	for i, key := range keys {
		cands, err := listCandidates(ctx, tx, key.Hash, key.Format, false)
		if err != nil {
			return nil, err
		}
		out[i] = cands
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return out, nil
}

func findEdition(ctx context.Context, q queryer, workID int64, formatName string) (EditionRow, bool, error) {
	var ed EditionRow
	err := q.QueryRow(ctx, `
		SELECT id, content_hash, remote_key
		FROM editions
		WHERE work_id = $1 AND format = $2
	`, workID, formatName).Scan(&ed.ID, &ed.Hash, &ed.RemoteKey)
	if errors.Is(err, pgx.ErrNoRows) {
		return EditionRow{}, false, nil
	}
	if err != nil {
		return EditionRow{}, false, err
	}
	return ed, true, nil
}

func listCandidates(ctx context.Context, q queryer, hash, formatName string, lock bool) ([]Candidate, error) {
	sql := `
		SELECT w.id, w.remote_id, w.title, e.id, e.remote_key
		FROM editions e
		JOIN works w ON w.id = e.work_id
		WHERE e.content_hash = $1 AND e.format = $2
		ORDER BY w.id, e.id`
	if lock {
		sql += ` FOR UPDATE OF w`
	}
	rows, err := q.Query(ctx, sql, hash, formatName)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Candidate{}
	for rows.Next() {
		var c Candidate
		if err := rows.Scan(&c.WorkID, &c.RemoteID, &c.Title, &c.EditionID, &c.RemoteKey); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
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
		SELECT work_id, format, remote_key, size_bytes, content_hash, object_key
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
		if err := erows.Scan(&workID, &ed.Format, &ed.RemoteKey, &ed.SizeBytes, &ed.ContentHash, &ed.ObjectKey); err != nil {
			return err
		}
		if i, ok := pos[workID]; ok {
			works[i].Editions = append(works[i].Editions, ed)
		}
	}
	return erows.Err()
}
