//go:build integration

package library

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"neolibrary/internal/config"
	"neolibrary/internal/format"
	"neolibrary/internal/model"
	"neolibrary/internal/storage"
	"neolibrary/internal/store"
	"neolibrary/migrations"
)

func integrationEnv(t *testing.T) (*Service, context.Context) {
	t.Helper()
	if os.Getenv("DATABASE_URL") == "" {
		t.Skip("DATABASE_URL not set")
	}
	cfg, err := config.Load()
	if err != nil {
		t.Skip(err)
	}
	ctx := context.Background()
	if err := migrations.Up(cfg.DatabaseURL); err != nil {
		t.Fatal(err)
	}
	pool, err := store.Connect(ctx, cfg.DatabaseURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	objects, err := storage.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := objects.EnsureBucket(ctx); err != nil {
		t.Skip(err)
	}
	st := store.New(pool)
	if _, err := pool.Exec(ctx, `
		TRUNCATE work_genres, editions, works RESTART IDENTITY;
		UPDATE revision_seq SET value = 0 WHERE id = 1;
	`); err != nil {
		t.Fatal(err)
	}
	return New(st, objects), ctx
}

func tempFile(t *testing.T, name string, data []byte) File {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	hash := hex.EncodeToString(sum[:])
	kind, ok := format.Detect(name)
	if !ok {
		t.Fatalf("unknown format %s", name)
	}
	return File{
		Path:   path,
		Size:   int64(len(data)),
		Hash:   hash,
		Format: kind.Format,
		Ext:    kind.Ext,
	}
}

func assertObjectKey(t *testing.T, w model.Work, want string) {
	t.Helper()
	if len(w.Editions) != 1 || w.Editions[0].ObjectKey == nil || *w.Editions[0].ObjectKey != want {
		t.Fatalf("object_key for %s: %#v", w.RemoteID, w.Editions)
	}
}

func TestCreateSecondCallSameFile(t *testing.T) {
	svc, ctx := integrationEnv(t)
	data := []byte("same bytes for create 200")
	file := tempFile(t, "book.epub", data)
	title := "Дюна"

	w1, created, err := svc.Create(ctx, Meta{Title: &title}, file)
	if err != nil || !created {
		t.Fatalf("first create: created=%v err=%v", created, err)
	}
	rev1 := w1.Revision

	w2, created, err := svc.Create(ctx, Meta{Title: &title, Author: ptr("Форм Автор")}, file)
	if err != nil {
		t.Fatal(err)
	}
	if created {
		t.Fatal("second create must return created=false (HTTP 200)")
	}
	if w2.RemoteID != w1.RemoteID {
		t.Fatalf("remote_id changed")
	}
	if w2.Revision != rev1 {
		t.Fatalf("revision grew: %d -> %d", rev1, w2.Revision)
	}
	if w2.Author != nil && *w2.Author == "Форм Автор" {
		t.Fatal("form author must not be written on 200")
	}
}

func TestCreateDifferentTitleSecondWork(t *testing.T) {
	svc, ctx := integrationEnv(t)
	data := []byte("shared object bytes")
	file := tempFile(t, "book.epub", data)
	t1 := "Дюна"
	t2 := "Игра Эндера"

	w1, _, err := svc.Create(ctx, Meta{Title: &t1}, file)
	if err != nil {
		t.Fatal(err)
	}
	w2, created, err := svc.Create(ctx, Meta{Title: &t2}, file)
	if err != nil || !created {
		t.Fatalf("second work: created=%v err=%v", created, err)
	}
	if w2.RemoteID == w1.RemoteID {
		t.Fatal("expected second work")
	}
	wantKey := format.ObjectKey(file.Hash)
	assertObjectKey(t, w1, wantKey)
	assertObjectKey(t, w2, wantKey)
}

func TestCreateRestoreUnkeyed(t *testing.T) {
	svc, ctx := integrationEnv(t)
	data := []byte("restore me")
	file := tempFile(t, "book.epub", data)
	title := "Дюна"

	w1, created, err := svc.Create(ctx, Meta{Title: &title}, file)
	if err != nil || !created {
		t.Fatal(err)
	}
	oldKey := *w1.Editions[0].RemoteKey

	wDel, err := svc.Delete(ctx, w1.RemoteID)
	if err != nil {
		t.Fatal(err)
	}
	if !wDel.Deleted || wDel.Editions[0].RemoteKey != nil {
		t.Fatal("expected deleted work without remote_key")
	}

	w2, created, err := svc.Create(ctx, Meta{Title: &title, Author: ptr("Не писать")}, file)
	if err != nil || !created {
		t.Fatalf("restore: created=%v err=%v", created, err)
	}
	if w2.RemoteID != w1.RemoteID {
		t.Fatal("same work")
	}
	if w2.Deleted {
		t.Fatal("deleted flag cleared")
	}
	newKey := w2.Editions[0].RemoteKey
	if newKey == nil || *newKey == oldKey {
		t.Fatalf("new remote_key expected, old was %s", oldKey)
	}
	if w2.Author != nil && *w2.Author == "Не писать" {
		t.Fatal("201 body must not take form author")
	}
	_, _, err = svc.FileURL(ctx, oldKey)
	if !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("old key: %v", err)
	}
}

func TestCreateParallelSameBytes(t *testing.T) {
	svc, ctx := integrationEnv(t)
	data := []byte("parallel upload dedupe")
	file := tempFile(t, "book.epub", data)
	title := "Дюна"
	meta := Meta{Title: &title}

	var wg sync.WaitGroup
	type createResult struct {
		id      string
		created bool
		err     error
	}
	results := make(chan createResult, 2)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w, created, err := svc.Create(ctx, meta, file)
			results <- createResult{id: w.RemoteID, created: created, err: err}
		}()
	}
	wg.Wait()
	close(results)
	var got []createResult
	for r := range results {
		if r.err != nil {
			t.Fatal(r.err)
		}
		got = append(got, r)
	}
	createdN := 0
	for _, r := range got {
		if r.created {
			createdN++
		}
	}
	// Второй вызов с теми же байтами и названием заканчивается без ошибки и с created == false.
	// 409 ambiguous здесь значит, что повторная сверка под pg_advisory_xact_lock не увидела коммит.
	if len(got) != 2 || createdN != 1 || got[0].id == "" || got[0].id != got[1].id {
		t.Fatalf("expected one create and one hit of the same work, got %+v", got)
	}
	cands, err := svc.store.ListCandidates(ctx, file.Hash, file.Format)
	if err != nil {
		t.Fatal(err)
	}
	keyed := 0
	for _, c := range cands {
		if c.RemoteKey != nil && *c.RemoteKey != "" {
			keyed++
		}
	}
	if keyed != 1 {
		t.Fatalf("expected one keyed edition, got %d keyed of %d", keyed, len(cands))
	}
}

func TestAddEditionAmbiguous(t *testing.T) {
	svc, ctx := integrationEnv(t)
	shared := []byte("add edition bytes")
	epub := tempFile(t, "a.epub", shared)
	// Второй формат: свой EPUB с другим хешем остановил бы AddEdition на format_exists
	// раньше сверки с чужим ключом. ambiguous — когда этого формата у произведения ещё нет.
	pdf := tempFile(t, "b.pdf", []byte("other work seed"))
	title := "Дюна"

	if _, _, err := svc.Create(ctx, Meta{Title: &title}, epub); err != nil {
		t.Fatal(err)
	}
	w2, _, err := svc.Create(ctx, Meta{Title: &title}, pdf)
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = svc.AddEdition(ctx, w2.RemoteID, epub)
	if !errors.Is(err, ErrAmbiguous) {
		t.Fatalf("got %v", err)
	}

	works, err := svc.List(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range works {
		if w.RemoteID != w2.RemoteID {
			continue
		}
		if len(w.Editions) != 1 || w.Editions[0].Format != pdf.Format {
			t.Fatalf("ambiguous must not add an edition: %+v", w.Editions)
		}
		return
	}
	t.Fatalf("work %s missing from index", w2.RemoteID)
}

func TestCheckFoundDeletedAfterDeleteOtherFormat(t *testing.T) {
	svc, ctx := integrationEnv(t)
	epubData := []byte("epub content")
	pdfData := []byte("pdf content")
	epub := tempFile(t, "book.epub", epubData)
	pdf := tempFile(t, "book.pdf", pdfData)
	title := "Мульти"

	w, _, err := svc.Create(ctx, Meta{Title: &title}, epub)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.AddEdition(ctx, w.RemoteID, pdf); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.Delete(ctx, w.RemoteID); err != nil {
		t.Fatal(err)
	}
	if _, created, err := svc.Create(ctx, Meta{Title: &title}, epub); err != nil || !created {
		t.Fatalf("restore epub: %v created=%v", err, created)
	}
	hits, err := svc.Check(ctx, []CheckBook{{
		Hash:   pdf.Hash,
		Format: pdf.Format,
		Title:  &title,
	}})
	if err != nil {
		t.Fatal(err)
	}
	if hits[0].Status != StatusFound || hits[0].Deleted == nil || !*hits[0].Deleted {
		t.Fatalf("pdf check: %+v", hits[0])
	}
	if hits[0].RemoteKey != "" {
		t.Fatal("deleted edition must not expose remote_key")
	}
	if _, created, err := svc.AddEdition(ctx, w.RemoteID, pdf); err != nil || !created {
		t.Fatalf("restore pdf: created=%v err=%v", created, err)
	}
}

func TestCreateSharedObjectSurvivesDelete(t *testing.T) {
	svc, ctx := integrationEnv(t)
	data := []byte("shared bucket object")
	file := tempFile(t, "book.epub", data)
	t1 := "Дюна"
	t2 := "Игра Эндера"

	w1, _, err := svc.Create(ctx, Meta{Title: &t1}, file)
	if err != nil {
		t.Fatal(err)
	}
	w2, _, err := svc.Create(ctx, Meta{Title: &t2}, file)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Delete(ctx, w1.RemoteID); err != nil {
		t.Fatal(err)
	}
	used, err := svc.store.ObjectKeyUsed(ctx, format.ObjectKey(file.Hash))
	if err != nil {
		t.Fatal(err)
	}
	if !used {
		t.Fatal("object must stay while w2 references it")
	}
	_, _, err = svc.FileURL(ctx, *w2.Editions[0].RemoteKey)
	if err != nil {
		t.Fatalf("w2 still downloadable: %v", err)
	}
}

func TestCheckRemoteKeyExtensions(t *testing.T) {
	svc, ctx := integrationEnv(t)
	cases := []struct {
		name   string
		suffix string
	}{
		{"page.htm", ".html"},
		{"book.azw", ".mobi"},
		{"notes.fb2.zip", ".fb2.zip"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			data := []byte("fmt " + tc.name)
			file := tempFile(t, tc.name, data)
			title := "Формат"
			w, _, err := svc.Create(ctx, Meta{Title: &title}, file)
			if err != nil {
				t.Fatal(err)
			}
			key := w.Editions[0].RemoteKey
			if key == nil || !stringsHasSuffix(*key, tc.suffix) {
				t.Fatalf("remote_key %v want suffix %s", key, tc.suffix)
			}
			hits, err := svc.Check(ctx, []CheckBook{
				{Hash: file.Hash, Format: file.Format, Title: &title},
			})
			if err != nil || hits[0].RemoteKey != *key {
				t.Fatalf("check remote_key %q", hits[0].RemoteKey)
			}
		})
	}
}

func stringsHasSuffix(s, suf string) bool {
	return len(s) >= len(suf) && s[len(s)-len(suf):] == suf
}

func TestDeleteIndexAndRepeat(t *testing.T) {
	svc, ctx := integrationEnv(t)
	data := []byte("delete flow")
	file := tempFile(t, "book.epub", data)
	title := "Удалить"
	w, _, err := svc.Create(ctx, Meta{Title: &title}, file)
	if err != nil {
		t.Fatal(err)
	}
	oldKey := *w.Editions[0].RemoteKey
	wDel, err := svc.Delete(ctx, w.RemoteID)
	if err != nil {
		t.Fatal(err)
	}
	if !wDel.Deleted {
		t.Fatal("work deleted")
	}
	for _, ed := range wDel.Editions {
		if ed.RemoteKey != nil {
			t.Fatal("edition must not expose remote_key after delete")
		}
	}
	works, err := svc.List(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(works) != 1 || !works[0].Deleted {
		t.Fatal("index lists deleted work")
	}
	_, _, err = svc.FileURL(ctx, oldKey)
	if !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("old GET /files: %v", err)
	}
	rev := wDel.Revision
	wAgain, err := svc.Delete(ctx, w.RemoteID)
	if err != nil {
		t.Fatal(err)
	}
	if wAgain.Revision != rev {
		t.Fatalf("repeat delete bumped revision %d -> %d", rev, wAgain.Revision)
	}
}
