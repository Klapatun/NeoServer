package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	"neolibrary/internal/library"
)

const validHash = "ab12cd34ef5678901234567890abcdef1234567890abcdef1234567890abcd"

func TestReadCheckEmptyBooks(t *testing.T) {
	body := `{"books":[]}`
	req := httptest.NewRequest("POST", "/editions/check", strings.NewReader(body))
	books, err := readCheck(req)
	if err != nil {
		t.Fatal(err)
	}
	if len(books) != 0 {
		t.Fatalf("got %d books", len(books))
	}
}

func TestReadCheckLimitBooks(t *testing.T) {
	var sb strings.Builder
	sb.WriteString(`{"books":[`)
	for i := 0; i < 101; i++ {
		if i > 0 {
			sb.WriteString(",")
		}
		sb.WriteString(`{"file_name":"a.epub","content_hash":"`)
		sb.WriteString(validHash)
		sb.WriteString(`"}`)
	}
	sb.WriteString("]}")
	req := httptest.NewRequest("POST", "/editions/check", strings.NewReader(sb.String()))
	_, err := readCheck(req)
	if !errors.Is(err, library.ErrLimitExceeded) {
		t.Fatalf("got %v, want limit_exceeded", err)
	}
}

func TestReadCheckBodyLimit(t *testing.T) {
	big := bytes.Repeat([]byte("x"), 1<<20+1)
	req := httptest.NewRequest("POST", "/editions/check", bytes.NewReader(big))
	_, err := readCheck(req)
	if !errors.Is(err, library.ErrLimitExceeded) {
		t.Fatalf("got %v, want limit_exceeded", err)
	}
}

func TestReadCheckBadHashFailsWholeList(t *testing.T) {
	body := `{"books":[
		{"file_name":"a.epub","content_hash":"` + validHash + `"},
		{"file_name":"b.epub","content_hash":"not-a-hash"}
	]}`
	req := httptest.NewRequest("POST", "/editions/check", strings.NewReader(body))
	_, err := readCheck(req)
	if !errors.Is(err, library.ErrBadRequest) {
		t.Fatalf("got %v, want bad_request", err)
	}
}

func TestReadCheckUppercaseUUID(t *testing.T) {
	body := `{"books":[{"file_name":"a.epub","content_hash":"` + validHash + `","remote_id":"AAAAAAAA-AAAA-4AAA-8AAA-AAAAAAAAAAAA"}]}`
	req := httptest.NewRequest("POST", "/editions/check", strings.NewReader(body))
	_, err := readCheck(req)
	if !errors.Is(err, library.ErrBadRequest) {
		t.Fatalf("got %v, want bad_request", err)
	}
}

func TestCheckBooksBodyDeletedFalseInJSON(t *testing.T) {
	del := false
	hits := []library.CheckHit{{
		Status:    library.StatusFound,
		RemoteID:  "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
		RemoteKey: "e1.epub",
		Deleted:   &del,
	}}
	raw, err := json.Marshal(checkBooksBody(hits))
	if err != nil {
		t.Fatal(err)
	}
	s := string(raw)
	if !strings.Contains(s, `"deleted":false`) {
		t.Fatalf("json must contain deleted:false, got %s", s)
	}
	var probe struct {
		Books []struct {
			Deleted *bool `json:"deleted"`
		} `json:"books"`
	}
	if err := json.Unmarshal(raw, &probe); err != nil {
		t.Fatal(err)
	}
	if probe.Books[0].Deleted == nil || *probe.Books[0].Deleted {
		t.Fatalf("decoded deleted %#v", probe.Books[0].Deleted)
	}
}
