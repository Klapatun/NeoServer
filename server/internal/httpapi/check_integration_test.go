//go:build integration

package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"neolibrary/internal/config"
	"neolibrary/internal/library"
	"neolibrary/internal/storage"
	"neolibrary/internal/store"
	"neolibrary/migrations"
)

func integrationHandler(t *testing.T) http.Handler {
	t.Helper()
	cfg, err := config.Load()
	if err != nil {
		t.Skip(err)
	}
	ctx := t.Context()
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
	svc := library.New(store.New(pool), objects)
	return New(cfg.Token, svc)
}

func TestCheckHTTPEmptyBooks(t *testing.T) {
	h := integrationHandler(t)
	req := httptest.NewRequest(http.MethodPost, "/editions/check", strings.NewReader(`{"books":[]}`))
	req.Header.Set("Authorization", "Bearer "+mustToken(t))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d body %s", rec.Code, rec.Body.String())
	}
	var out checkBody
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Books) != 0 {
		t.Fatalf("got %#v", out.Books)
	}
}

func mustToken(t *testing.T) string {
	t.Helper()
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	return cfg.Token
}