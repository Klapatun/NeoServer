package library

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"neolibrary/internal/format"
	"neolibrary/internal/model"
	"neolibrary/internal/storage"
	"neolibrary/internal/store"
)

var (
	ErrNotFound      = store.ErrNotFound
	ErrDeleted       = errors.New("deleted")
	ErrFormatExists  = errors.New("format exists")
	ErrBadRequest    = errors.New("bad request")
	ErrUnknownFormat = errors.New("unknown format")
	ErrAmbiguous     = errors.New("ambiguous")
	ErrLimitExceeded = errors.New("limit exceeded")
)

type Text struct {
	Set   bool
	Value *string
}

type Patch struct {
	Title       Text
	Author      Text
	Publisher   Text
	Description Text
	Series      Text
	GenresSet   bool
	Genres      []string
}

func (p Patch) Empty() bool {
	return !p.Title.Set && !p.Author.Set && !p.Publisher.Set &&
		!p.Description.Set && !p.Series.Set && !p.GenresSet
}

type Meta struct {
	Title       *string
	Author      *string
	Publisher   *string
	Description *string
	Series      *string
	Genres      []string
}

type File struct {
	Path      string
	Size      int64
	Hash      string
	Format    string
	Ext       string
	ObjectKey string
}

type Service struct {
	store   *store.Store
	objects *storage.Client
}

func New(st *store.Store, objects *storage.Client) *Service {
	return &Service{store: st, objects: objects}
}

func (s *Service) List(ctx context.Context, since int64) ([]model.Work, error) {
	return s.store.List(ctx, since)
}

func (s *Service) Patch(ctx context.Context, remoteID string, patch Patch) (model.Work, error) {
	if patch.Empty() {
		return model.Work{}, ErrBadRequest
	}
	if patch.GenresSet {
		patch.Genres = normalizeGenres(patch.Genres)
	}
	var out model.Work
	err := s.store.Run(ctx, func(tx *store.Tx) error {
		w, err := tx.Lock(ctx, remoteID)
		if err != nil {
			return err
		}
		if w.Deleted {
			return ErrDeleted
		}
		rev, err := tx.Bump(ctx)
		if err != nil {
			return err
		}
		fields := map[string]*string{}
		if patch.Title.Set {
			fields["title"] = patch.Title.Value
		}
		if patch.Author.Set {
			fields["author"] = patch.Author.Value
		}
		if patch.Publisher.Set {
			fields["publisher"] = patch.Publisher.Value
		}
		if patch.Description.Set {
			fields["description"] = patch.Description.Value
		}
		if patch.Series.Set {
			fields["series"] = patch.Series.Value
		}
		if err := tx.UpdateTexts(ctx, w.ID, rev, fields); err != nil {
			return err
		}
		if patch.GenresSet {
			if err := tx.ReplaceGenres(ctx, w.ID, patch.Genres); err != nil {
				return err
			}
		}
		out, err = tx.Load(ctx, remoteID)
		return err
	})
	return out, err
}

func (s *Service) MarkRead(ctx context.Context, remoteID string, lastRead int64) (model.Work, error) {
	var out model.Work
	err := s.store.Run(ctx, func(tx *store.Tx) error {
		w, err := tx.Lock(ctx, remoteID)
		if err != nil {
			return err
		}
		if w.Deleted {
			return ErrDeleted
		}
		// NULL меньше любого числа. Ревизия растёт только если значение выросло.
		if w.LastRead != nil && *w.LastRead >= lastRead {
			out, err = tx.Load(ctx, remoteID)
			return err
		}
		rev, err := tx.Bump(ctx)
		if err != nil {
			return err
		}
		if err := tx.SetLastRead(ctx, w.ID, rev, lastRead); err != nil {
			return err
		}
		out, err = tx.Load(ctx, remoteID)
		return err
	})
	return out, err
}

func (s *Service) Delete(ctx context.Context, remoteID string) (model.Work, error) {
	var out model.Work
	var keys []string
	err := s.store.Run(ctx, func(tx *store.Tx) error {
		w, err := tx.Lock(ctx, remoteID)
		if err != nil {
			return err
		}
		// Повторное удаление не двигает ревизию и не ищет объекты: ключей уже нет.
		if w.Deleted {
			out, err = tx.Load(ctx, remoteID)
			return err
		}
		keys, err = tx.EditionObjectKeys(ctx, w.ID)
		if err != nil {
			return err
		}
		rev, err := tx.Bump(ctx)
		if err != nil {
			return err
		}
		if err := tx.SetDeleted(ctx, w.ID, rev); err != nil {
			return err
		}
		if err := tx.ClearEditionKeys(ctx, w.ID); err != nil {
			return err
		}
		out, err = tx.Load(ctx, remoteID)
		return err
	})
	if err != nil {
		return model.Work{}, err
	}
	s.removeObjects(keys)
	return out, nil
}

func (s *Service) Check(ctx context.Context, books []CheckBook) ([]CheckHit, error) {
	hits := make([]CheckHit, len(books))
	if len(books) == 0 {
		return hits, nil
	}
	keys := make([]store.EditionKey, len(books))
	for i, b := range books {
		keys[i] = store.EditionKey{Hash: b.Hash, Format: b.Format}
	}
	sets, err := s.store.MatchEditions(ctx, keys)
	if err != nil {
		return nil, err
	}
	for i, b := range books {
		d := selectEdition(b.RemoteID, b.Title, toCandidates(sets[i]))
		hits[i] = CheckHit{
			TmpID:     b.TmpID,
			Status:    d.status,
			RemoteID:  d.remoteID,
			RemoteKey: d.remoteKey,
			Deleted:   d.deleted,
		}
	}
	return hits, nil
}

// Create создаёт произведение или возвращает уже лежащее.
// created == false — издание с ключом, ответ 200. created == true — новая книга
// или восстановление издания без ключа, ответ 201.
func (s *Service) Create(ctx context.Context, meta Meta, file File) (model.Work, bool, error) {
	if err := bindObjectKey(&file); err != nil {
		return model.Work{}, false, err
	}
	meta.Genres = normalizeGenres(meta.Genres)
	pre, err := s.store.ListCandidates(ctx, file.Hash, file.Format)
	if err != nil {
		return model.Work{}, false, err
	}
	if selectEdition("", meta.Title, toCandidates(pre)).status == StatusAmbiguous {
		return model.Work{}, false, ErrAmbiguous
	}
	uploaded, err := s.ensureObject(ctx, file)
	if err != nil {
		return model.Work{}, false, err
	}
	var out model.Work
	created := false
	err = s.store.Run(ctx, func(tx *store.Tx) error {
		// Первым — замок по хешу и формату, затем повторная сверка.
		// Обратный порядок с AddEdition даёт взаимную блокировку.
		if err := tx.LockHashFormat(ctx, file.Hash, file.Format); err != nil {
			return err
		}
		rows, err := tx.LockCandidates(ctx, file.Hash, file.Format)
		if err != nil {
			return err
		}
		d := selectEdition("", meta.Title, toCandidates(rows))
		switch d.status {
		case StatusAmbiguous:
			return ErrAmbiguous
		case StatusFound:
			if d.deleted != nil && *d.deleted {
				rev, err := tx.Bump(ctx)
				if err != nil {
					return err
				}
				if err := tx.Undelete(ctx, d.workID, rev); err != nil {
					return err
				}
				if err := tx.RestoreEdition(ctx, d.editionID, file.Ext, file.ObjectKey); err != nil {
					return err
				}
				created = true
			}
			out, err = tx.Load(ctx, d.remoteID)
			return err
		default:
			rev, err := tx.Bump(ctx)
			if err != nil {
				return err
			}
			id, remoteID, err := tx.InsertWork(ctx, rev, meta.Title, meta.Author, meta.Publisher, meta.Description, meta.Series)
			if err != nil {
				return err
			}
			if err := tx.ReplaceGenres(ctx, id, meta.Genres); err != nil {
				return err
			}
			if err := tx.InsertEdition(ctx, id, file.Format, file.Ext, file.Size, file.Hash, file.ObjectKey); err != nil {
				return err
			}
			created = true
			out, err = tx.Load(ctx, remoteID)
			return err
		}
	})
	if err != nil {
		if uploaded {
			s.removeIfUnused(file)
		}
		return model.Work{}, false, err
	}
	if err := s.ensureStoredObject(ctx, file, out); err != nil {
		return model.Work{}, false, err
	}
	return out, created, nil
}

// AddEdition добавляет издание.
// created == false — тот же формат и хеш, ключ уже есть: ответ 200.
// created == true — новая строка или файл вернулся в строку без ключа: ответ 201.
func (s *Service) AddEdition(ctx context.Context, remoteID string, file File) (model.Work, bool, error) {
	if err := bindObjectKey(&file); err != nil {
		return model.Work{}, false, err
	}
	uploaded, err := s.prepareAddEdition(ctx, remoteID, file)
	if err != nil {
		return model.Work{}, false, err
	}
	var out model.Work
	created := false
	err = s.store.Run(ctx, func(tx *store.Tx) error {
		if err := tx.LockHashFormat(ctx, file.Hash, file.Format); err != nil {
			return err
		}
		w, err := tx.Lock(ctx, remoteID)
		if err != nil {
			return err
		}
		if w.Deleted {
			return ErrDeleted
		}
		ed, ok, err := tx.FindEdition(ctx, w.ID, file.Format)
		if err != nil {
			return err
		}
		if ok {
			if ed.Hash != file.Hash {
				return ErrFormatExists
			}
			if hasRemoteKey(ed.RemoteKey) {
				out, err = tx.Load(ctx, remoteID)
				return err
			}
			rev, err := tx.Bump(ctx)
			if err != nil {
				return err
			}
			if err := tx.UpdateTexts(ctx, w.ID, rev, nil); err != nil {
				return err
			}
			if err := tx.RestoreEdition(ctx, ed.ID, file.Ext, file.ObjectKey); err != nil {
				return err
			}
			created = true
			out, err = tx.Load(ctx, remoteID)
			return err
		}
		rows, err := tx.ListCandidates(ctx, file.Hash, file.Format)
		if err != nil {
			return err
		}
		if otherHasKeyed(w.RemoteID, w.Title, toCandidates(rows)) {
			return ErrAmbiguous
		}
		rev, err := tx.Bump(ctx)
		if err != nil {
			return err
		}
		if err := tx.UpdateTexts(ctx, w.ID, rev, nil); err != nil {
			return err
		}
		if err := tx.InsertEdition(ctx, w.ID, file.Format, file.Ext, file.Size, file.Hash, file.ObjectKey); err != nil {
			return err
		}
		created = true
		out, err = tx.Load(ctx, remoteID)
		return err
	})
	if err != nil {
		if uploaded {
			s.removeIfUnused(file)
		}
		return model.Work{}, false, err
	}
	if err := s.ensureStoredObject(ctx, file, out); err != nil {
		return model.Work{}, false, err
	}
	return out, created, nil
}

// prepareAddEdition заливает байты до транзакции. На 404 и 409 объект не кладётся.
func (s *Service) prepareAddEdition(ctx context.Context, remoteID string, file File) (bool, error) {
	head, err := s.store.FindWork(ctx, remoteID)
	if err != nil {
		return false, err
	}
	if head.Deleted {
		return false, ErrDeleted
	}
	ed, ok, err := s.store.FindEdition(ctx, head.ID, file.Format)
	if err != nil {
		return false, err
	}
	if ok && ed.Hash != file.Hash {
		return false, ErrFormatExists
	}
	if !ok {
		rows, err := s.store.ListCandidates(ctx, file.Hash, file.Format)
		if err != nil {
			return false, err
		}
		if otherHasKeyed(head.RemoteID, head.Title, toCandidates(rows)) {
			return false, ErrAmbiguous
		}
	}
	return s.ensureObject(ctx, file)
}

func (s *Service) FileURL(ctx context.Context, remoteKey string) (string, int, error) {
	objectKey, err := s.store.ObjectKey(ctx, remoteKey)
	if err != nil {
		return "", 0, err
	}
	return s.objects.PresignGet(ctx, objectKey, remoteKey)
}

func bindObjectKey(file *File) error {
	if len(file.Hash) != 64 {
		return fmt.Errorf("content hash must be 64 hex characters")
	}
	file.ObjectKey = format.ObjectKey(file.Hash)
	return nil
}

func (s *Service) ensureObject(ctx context.Context, file File) (bool, error) {
	exists, err := s.objects.Exists(ctx, file.ObjectKey)
	if err != nil {
		return false, err
	}
	if exists {
		return false, nil
	}
	if err := s.objects.Put(ctx, file.ObjectKey, file.Path, file.Size); err != nil {
		return false, err
	}
	return true, nil
}

func toCandidates(rows []store.Candidate) []editionCandidate {
	out := make([]editionCandidate, len(rows))
	for i, r := range rows {
		out[i] = editionCandidate{
			workID:    r.WorkID,
			editionID: r.EditionID,
			remoteID:  r.RemoteID,
			title:     r.Title,
			remoteKey: r.RemoteKey,
		}
	}
	return out
}

// ensureStoredObject повторяет Put, если у отдаваемого издания есть object_key, а объекта нет.
// Строка каталога при этом не меняется. Exists и Put идут под session-level замком на object_key,
// уже после коммита: удаление не сотрёт байты, пока этот ответ их ещё проверяет.
func (s *Service) ensureStoredObject(ctx context.Context, file File, work model.Work) error {
	for _, ed := range work.Editions {
		if ed.Format != file.Format || ed.ObjectKey == nil || *ed.ObjectKey == "" {
			continue
		}
		copyFile := file
		copyFile.ObjectKey = *ed.ObjectKey
		return s.store.WithObjectKeyLock(ctx, copyFile.ObjectKey, func(ctx context.Context, _ *store.ObjectSession) error {
			_, err := s.ensureObject(ctx, copyFile)
			return err
		})
	}
	return nil
}

// removeIfUnused убирает объект, залитый в этом запросе, если на object_key нет ссылок.
// Издание без ключа ссылкой не считается: у него object_key пуст.
func (s *Service) removeIfUnused(file File) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	s.deleteObjectIfUnused(ctx, file.ObjectKey)
}

// removeObjects стирает объекты после коммита. Каталожная транзакция к этому моменту закрыта.
// На время проверки ссылки и DeleteObject удерживается отдельное соединение с замком на object_key.
// Ошибка хранилища пишется в лог и не отменяет пометку deleted.
func (s *Service) removeObjects(keys []string) {
	if len(keys) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	seen := make(map[string]struct{}, len(keys))
	for _, key := range keys {
		if key == "" {
			continue
		}
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		s.deleteObjectIfUnused(ctx, key)
	}
}

// deleteObjectIfUnused стирает объект, если на object_key нет ссылки.
// Повторное чтение и DeleteObject идут под тем же session-level замком, что и финальный Put.
// Каталожная транзакция уже завершена: решение принимается заново, а не по снимку до коммита заливки.
func (s *Service) deleteObjectIfUnused(ctx context.Context, objectKey string) {
	err := s.store.WithObjectKeyLock(ctx, objectKey, func(ctx context.Context, session *store.ObjectSession) error {
		used, err := session.ObjectKeyUsed(ctx)
		if err != nil {
			log.Printf("check object %s: %v", objectKey, err)
			return nil
		}
		if used {
			return nil
		}
		if err := s.objects.Delete(ctx, objectKey); err != nil {
			log.Printf("delete object %s: %v", objectKey, err)
		}
		return nil
	})
	if err != nil {
		log.Printf("lock object %s: %v", objectKey, err)
	}
}
