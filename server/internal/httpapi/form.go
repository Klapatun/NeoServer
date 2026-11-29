package httpapi

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"unicode/utf8"

	"neolibrary/internal/format"
	"neolibrary/internal/library"
)

func parseSince(r *http.Request) (int64, error) {
	raw := r.URL.Query().Get("since")
	if raw == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n < 0 {
		return 0, library.ErrBadRequest
	}
	return n, nil
}

func readJSONBody(r *http.Request, limit int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil || int64(len(b)) > limit || len(bytes.TrimSpace(b)) == 0 {
		return nil, library.ErrBadRequest
	}
	return b, nil
}

func readPatch(r *http.Request) (library.Patch, error) {
	body, err := readJSONBody(r, 1<<20)
	if err != nil {
		return library.Patch{}, err
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(body, &raw); err != nil {
		return library.Patch{}, library.ErrBadRequest
	}
	var patch library.Patch
	if err := applyText(raw, "title", &patch.Title); err != nil {
		return library.Patch{}, err
	}
	if err := applyText(raw, "author", &patch.Author); err != nil {
		return library.Patch{}, err
	}
	if err := applyText(raw, "publisher", &patch.Publisher); err != nil {
		return library.Patch{}, err
	}
	if err := applyText(raw, "description", &patch.Description); err != nil {
		return library.Patch{}, err
	}
	if err := applyText(raw, "series", &patch.Series); err != nil {
		return library.Patch{}, err
	}
	if msg, ok := raw["genres"]; ok {
		genres, err := parseGenres(msg)
		if err != nil {
			return library.Patch{}, err
		}
		patch.GenresSet = true
		patch.Genres = genres
	}
	if patch.Empty() {
		return library.Patch{}, library.ErrBadRequest
	}
	return patch, nil
}

func applyText(raw map[string]json.RawMessage, key string, dst *library.Text) error {
	msg, ok := raw[key]
	if !ok {
		return nil
	}
	val, err := nullableJSONString(msg)
	if err != nil {
		return err
	}
	*dst = library.Text{Set: true, Value: val}
	return nil
}

func nullableJSONString(msg json.RawMessage) (*string, error) {
	if bytes.Equal(bytes.TrimSpace(msg), []byte("null")) {
		return nil, nil
	}
	var s string
	if err := json.Unmarshal(msg, &s); err != nil {
		return nil, library.ErrBadRequest
	}
	if s == "" {
		return nil, nil
	}
	return &s, nil
}

func parseGenres(msg json.RawMessage) ([]string, error) {
	if bytes.Equal(bytes.TrimSpace(msg), []byte("null")) {
		return []string{}, nil
	}
	var genres []string
	if err := json.Unmarshal(msg, &genres); err != nil {
		return nil, library.ErrBadRequest
	}
	if genres == nil {
		return []string{}, nil
	}
	return genres, nil
}

func readLastRead(r *http.Request) (int64, error) {
	body, err := readJSONBody(r, 1<<20)
	if err != nil {
		return 0, err
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	var payload struct {
		LastRead *int64 `json:"last_read"`
	}
	if err := dec.Decode(&payload); err != nil {
		return 0, library.ErrBadRequest
	}
	var extra any
	if err := dec.Decode(&extra); !errorsIsEOF(err) {
		return 0, library.ErrBadRequest
	}
	if payload.LastRead == nil {
		return 0, library.ErrBadRequest
	}
	return *payload.LastRead, nil
}

func errorsIsEOF(err error) bool {
	return err == io.EOF
}

func readMultipart(r *http.Request, allowMeta bool) (file library.File, meta library.Meta, err error) {
	defer func() {
		if err != nil {
			removeFile(file)
			file = library.File{}
		}
	}()

	mr, err := r.MultipartReader()
	if err != nil {
		return file, meta, library.ErrBadRequest
	}
	sawFile := false
	seenText := map[string]struct{}{}
	for {
		part, perr := mr.NextPart()
		if perr == io.EOF {
			break
		}
		if perr != nil {
			return file, meta, library.ErrBadRequest
		}
		name := part.FormName()
		switch name {
		case "file":
			if sawFile {
				part.Close()
				return file, meta, library.ErrBadRequest
			}
			sawFile = true
			saved, serr := saveFile(part)
			part.Close()
			if serr != nil {
				return file, meta, serr
			}
			file = saved
		case "title", "author", "publisher", "description", "series":
			if !allowMeta {
				part.Close()
				return file, meta, library.ErrBadRequest
			}
			if _, ok := seenText[name]; ok {
				part.Close()
				return file, meta, library.ErrBadRequest
			}
			seenText[name] = struct{}{}
			text, terr := readText(part)
			part.Close()
			if terr != nil {
				return file, meta, terr
			}
			setText(&meta, name, text)
		case "genres":
			if !allowMeta {
				part.Close()
				return file, meta, library.ErrBadRequest
			}
			text, terr := readText(part)
			part.Close()
			if terr != nil {
				return file, meta, terr
			}
			meta.Genres = append(meta.Genres, text)
		default:
			if !allowMeta {
				part.Close()
				return file, meta, library.ErrBadRequest
			}
			_, cerr := io.Copy(io.Discard, part)
			part.Close()
			if cerr != nil {
				return file, meta, library.ErrBadRequest
			}
		}
	}
	if !sawFile {
		return file, meta, library.ErrBadRequest
	}
	return file, meta, nil
}

func saveFile(part *multipart.Part) (library.File, error) {
	kind, ok := format.Detect(part.FileName())
	if !ok {
		return library.File{}, library.ErrUnknownFormat
	}
	tmp, err := os.CreateTemp("", "neolib-*")
	if err != nil {
		return library.File{}, err
	}
	name := tmp.Name()
	hash := sha256.New()
	n, copyErr := io.Copy(tmp, io.TeeReader(part, hash))
	closeErr := tmp.Close()
	if copyErr != nil {
		os.Remove(name)
		return library.File{}, copyErr
	}
	if closeErr != nil {
		os.Remove(name)
		return library.File{}, closeErr
	}
	return library.File{
		Path:   name,
		Size:   n,
		Hash:   hex.EncodeToString(hash.Sum(nil)),
		Format: kind.Format,
		Ext:    kind.Ext,
	}, nil
}

func readText(part *multipart.Part) (string, error) {
	b, err := io.ReadAll(io.LimitReader(part, 1<<20+1))
	if err != nil || len(b) > 1<<20 || !utf8.Valid(b) {
		return "", library.ErrBadRequest
	}
	return string(b), nil
}

func setText(meta *library.Meta, name, value string) {
	p := nullable(value)
	switch name {
	case "title":
		meta.Title = p
	case "author":
		meta.Author = p
	case "publisher":
		meta.Publisher = p
	case "description":
		meta.Description = p
	case "series":
		meta.Series = p
	}
}

func nullable(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func removeFile(file library.File) {
	if file.Path != "" {
		os.Remove(file.Path)
	}
}

var (
	contentHashPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
	remoteIDPattern    = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
)

func readCheck(r *http.Request) ([]library.CheckBook, error) {
	b, err := io.ReadAll(io.LimitReader(r.Body, 1<<20+1))
	if err != nil {
		return nil, library.ErrBadRequest
	}
	if int64(len(b)) > 1<<20 {
		return nil, library.ErrLimitExceeded
	}
	if len(bytes.TrimSpace(b)) == 0 {
		return nil, library.ErrBadRequest
	}
	var root map[string]json.RawMessage
	if err := json.Unmarshal(b, &root); err != nil || root == nil {
		return nil, library.ErrBadRequest
	}
	msg, ok := root["books"]
	if !ok || bytes.Equal(bytes.TrimSpace(msg), []byte("null")) {
		return nil, library.ErrBadRequest
	}
	var elems []json.RawMessage
	if err := json.Unmarshal(msg, &elems); err != nil {
		return nil, library.ErrBadRequest
	}
	if len(elems) > 100 {
		return nil, library.ErrLimitExceeded
	}
	books := make([]library.CheckBook, 0, len(elems))
	for _, el := range elems {
		book, err := parseCheckBook(el)
		if err != nil {
			return nil, err
		}
		books = append(books, book)
	}
	return books, nil
}

func parseCheckBook(el json.RawMessage) (library.CheckBook, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(el, &obj); err != nil || obj == nil {
		return library.CheckBook{}, library.ErrBadRequest
	}
	var book library.CheckBook
	msg, ok := obj["file_name"]
	if !ok {
		return library.CheckBook{}, library.ErrBadRequest
	}
	name, isNull, err := jsonString(msg)
	if err != nil {
		return library.CheckBook{}, err
	}
	if isNull || name == "" {
		return library.CheckBook{}, library.ErrBadRequest
	}
	kind, ok := format.Detect(name)
	if !ok {
		return library.CheckBook{}, library.ErrUnknownFormat
	}
	book.Format = kind.Format

	msg, ok = obj["content_hash"]
	if !ok {
		return library.CheckBook{}, library.ErrBadRequest
	}
	hash, isNull, err := jsonString(msg)
	if err != nil {
		return library.CheckBook{}, err
	}
	if isNull || !contentHashPattern.MatchString(hash) {
		return library.CheckBook{}, library.ErrBadRequest
	}
	book.Hash = hash

	if msg, ok = obj["remote_id"]; ok {
		id, isNull, err := jsonString(msg)
		if err != nil {
			return library.CheckBook{}, err
		}
		if !isNull && id != "" {
			if !remoteIDPattern.MatchString(id) {
				return library.CheckBook{}, library.ErrBadRequest
			}
			book.RemoteID = id
		}
	}

	if msg, ok = obj["title"]; ok {
		title, isNull, err := jsonString(msg)
		if err != nil {
			return library.CheckBook{}, err
		}
		if !isNull {
			book.Title = &title
		}
	}

	if msg, ok = obj["tmp_id"]; ok {
		tmp, isNull, err := jsonString(msg)
		if err != nil {
			return library.CheckBook{}, err
		}
		if !isNull && tmp != "" {
			if len(tmp) > 128 {
				return library.CheckBook{}, library.ErrBadRequest
			}
			book.TmpID = tmp
		}
	}
	return book, nil
}

func jsonString(msg json.RawMessage) (string, bool, error) {
	if bytes.Equal(bytes.TrimSpace(msg), []byte("null")) {
		return "", true, nil
	}
	var s string
	if err := json.Unmarshal(msg, &s); err != nil {
		return "", false, library.ErrBadRequest
	}
	return s, false, nil
}
