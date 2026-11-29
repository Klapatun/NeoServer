package httpapi

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log"
	"net/http"

	"neolibrary/internal/library"
	"neolibrary/internal/model"
)

type handler struct {
	svc *library.Service
}

func New(token string, svc *library.Service) http.Handler {
	h := &handler{svc: svc}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /index", h.index)
	mux.HandleFunc("GET /files/{remote_key}", h.file)
	mux.HandleFunc("PATCH /works/{remote_id}", h.patch)
	mux.HandleFunc("POST /works/{remote_id}/read", h.markRead)
	mux.HandleFunc("POST /works", h.create)
	mux.HandleFunc("POST /works/{remote_id}/editions", h.addEdition)
	mux.HandleFunc("POST /editions/check", h.check)
	mux.HandleFunc("DELETE /works/{remote_id}", h.remove)
	return &authMiddleware{token: token, next: mux}
}

type authMiddleware struct {
	token string
	next  http.Handler
}

func (a *authMiddleware) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !bearerOK(r.Header.Get("Authorization"), a.token) {
		w.WriteHeader(http.StatusUnauthorized)
		log.Printf("%s %s -> 401", r.Method, r.URL.RequestURI())
		return
	}
	sw := &statusWriter{ResponseWriter: w}
	a.next.ServeHTTP(sw, r)
	status := sw.status
	if status == 0 {
		status = http.StatusOK
	}
	log.Printf("%s %s -> %d", r.Method, r.URL.RequestURI(), status)
}

func bearerOK(header, token string) bool {
	const prefix = "Bearer "
	if len(header) != len(prefix)+len(token) || len(header) < len(prefix) {
		return false
	}
	if subtle.ConstantTimeCompare([]byte(header[:len(prefix)]), []byte(prefix)) != 1 {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(header[len(prefix):]), []byte(token)) == 1
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (s *statusWriter) WriteHeader(code int) {
	if s.status == 0 {
		s.status = code
	}
	s.ResponseWriter.WriteHeader(code)
}

type errorBody struct {
	Error string `json:"error"`
}

type indexBody struct {
	Works []model.Work `json:"works"`
}

type fileBody struct {
	URL       string `json:"url"`
	ExpiresIn int    `json:"expires_in"`
}

type checkBody struct {
	Books []checkBookBody `json:"books"`
}

type checkBookBody struct {
	TmpID     string  `json:"tmp_id,omitempty"`
	RemoteID  *string `json:"remote_id,omitempty"`
	RemoteKey *string `json:"remote_key,omitempty"`
	Deleted   *bool   `json:"deleted,omitempty"`
	Status    string  `json:"status"`
}

func (h *handler) index(w http.ResponseWriter, r *http.Request) {
	since, err := parseSince(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	works, err := h.svc.List(r.Context(), since)
	if err != nil {
		writeErr(w, err)
		return
	}
	if works == nil {
		works = []model.Work{}
	}
	writeJSON(w, http.StatusOK, indexBody{Works: works})
}

func (h *handler) file(w http.ResponseWriter, r *http.Request) {
	url, expires, err := h.svc.FileURL(r.Context(), r.PathValue("remote_key"))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, fileBody{URL: url, ExpiresIn: expires})
}

func (h *handler) patch(w http.ResponseWriter, r *http.Request) {
	patch, err := readPatch(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	work, err := h.svc.Patch(r.Context(), r.PathValue("remote_id"), patch)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, work)
}

func (h *handler) markRead(w http.ResponseWriter, r *http.Request) {
	lastRead, err := readLastRead(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	work, err := h.svc.MarkRead(r.Context(), r.PathValue("remote_id"), lastRead)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, work)
}

func (h *handler) create(w http.ResponseWriter, r *http.Request) {
	file, meta, err := readMultipart(r, true)
	if file.Path != "" {
		defer removeFile(file)
	}
	if err != nil {
		writeErr(w, err)
		return
	}
	work, created, err := h.svc.Create(r.Context(), meta, file)
	if err != nil {
		writeErr(w, err)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	writeJSON(w, status, work)
}

func (h *handler) check(w http.ResponseWriter, r *http.Request) {
	books, err := readCheck(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	hits, err := h.svc.Check(r.Context(), books)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, checkBooksBody(hits))
}

func (h *handler) addEdition(w http.ResponseWriter, r *http.Request) {
	file, _, err := readMultipart(r, false)
	if file.Path != "" {
		defer removeFile(file)
	}
	if err != nil {
		writeErr(w, err)
		return
	}
	work, created, err := h.svc.AddEdition(r.Context(), r.PathValue("remote_id"), file)
	if err != nil {
		writeErr(w, err)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	writeJSON(w, status, work)
}

func (h *handler) remove(w http.ResponseWriter, r *http.Request) {
	work, err := h.svc.Delete(r.Context(), r.PathValue("remote_id"))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, work)
}

func writeErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, library.ErrBadRequest):
		writeJSON(w, http.StatusBadRequest, errorBody{Error: "bad_request"})
	case errors.Is(err, library.ErrUnknownFormat):
		writeJSON(w, http.StatusBadRequest, errorBody{Error: "unknown_format"})
	case errors.Is(err, library.ErrLimitExceeded):
		writeJSON(w, http.StatusBadRequest, errorBody{Error: "limit_exceeded"})
	case errors.Is(err, library.ErrNotFound):
		writeJSON(w, http.StatusNotFound, errorBody{Error: "not_found"})
	case errors.Is(err, library.ErrDeleted):
		writeJSON(w, http.StatusConflict, errorBody{Error: "deleted"})
	case errors.Is(err, library.ErrFormatExists):
		writeJSON(w, http.StatusConflict, errorBody{Error: "format_exists"})
	case errors.Is(err, library.ErrAmbiguous):
		writeJSON(w, http.StatusConflict, errorBody{Error: "ambiguous"})
	default:
		log.Printf("request failed: %v", err)
		writeJSON(w, http.StatusInternalServerError, errorBody{Error: "internal"})
	}
}

func checkBooksBody(hits []library.CheckHit) checkBody {
	books := make([]checkBookBody, len(hits))
	for i, hit := range hits {
		item := checkBookBody{
			TmpID:   hit.TmpID,
			Status:  hit.Status,
			Deleted: hit.Deleted,
		}
		if hit.RemoteID != "" {
			id := hit.RemoteID
			item.RemoteID = &id
		}
		if hit.RemoteKey != "" {
			key := hit.RemoteKey
			item.RemoteKey = &key
		}
		books[i] = item
	}
	return checkBody{Books: books}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		log.Printf("write json: %v", err)
	}
}
