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
	err := s.store.Run(ctx, func(tx *store.Tx) error {
		w, err := tx.Lock(ctx, remoteID)
		if err != nil {
			return err
		}
		// Повторное удаление не двигает ревизию и не трогает издания.
		if w.Deleted {
			out, err = tx.Load(ctx, remoteID)
			return err
		}
		rev, err := tx.Bump(ctx)
		if err != nil {
			return err
		}
		if err := tx.SetDeleted(ctx, w.ID, rev); err != nil {
			return err
		}
		out, err = tx.Load(ctx, remoteID)
		return err
	})
	return out, err
}

func (s *Service) Create(ctx context.Context, meta Meta, file File) (model.Work, error) {
	if err := bindObjectKey(&file); err != nil {
		return model.Work{}, err
	}
	meta.Genres = normalizeGenres(meta.Genres)
	uploaded, err := s.ensureObject(ctx, file)
	if err != nil {
		return model.Work{}, err
	}
	var out model.Work
	err = s.store.Run(ctx, func(tx *store.Tx) error {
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
		out, err = tx.Load(ctx, remoteID)
		return err
	})
	if err != nil {
		if uploaded {
			s.removeIfUnused(file)
		}
		return model.Work{}, err
	}
	return out, nil
}

// AddEdition добавляет издание. created == false, если тот же формат и тот же хеш уже есть:
// ответ 200, вторая строка и второй файл не создаются.
func (s *Service) AddEdition(ctx context.Context, remoteID string, file File) (model.Work, bool, error) {
	if err := bindObjectKey(&file); err != nil {
		return model.Work{}, false, err
	}
	var out model.Work
	created := false
	var uploaded bool
	err := s.store.Run(ctx, func(tx *store.Tx) error {
		w, err := tx.Lock(ctx, remoteID)
		if err != nil {
			return err
		}
		if w.Deleted {
			return ErrDeleted
		}
		hash, ok, err := tx.EditionHash(ctx, w.ID, file.Format)
		if err != nil {
			return err
		}
		if ok {
			if hash == file.Hash {
				out, err = tx.Load(ctx, remoteID)
				return err
			}
			return ErrFormatExists
		}
		uploaded, err = s.ensureObject(ctx, file)
		if err != nil {
			return err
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
	return out, created, nil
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

// removeIfUnused убирает объект, залитый в этом запросе, если строка издания не сохранилась.
// Чужой объект с тем же хешем не удаляется.
func (s *Service) removeIfUnused(file File) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	used, err := s.store.HashUsed(ctx, file.Hash)
	if err != nil {
		log.Printf("check object %s: %v", file.ObjectKey, err)
		return
	}
	if used {
		return
	}
	if err := s.objects.Delete(ctx, file.ObjectKey); err != nil {
		log.Printf("delete object %s: %v", file.ObjectKey, err)
	}
}
