package model

// Work — произведение в форме элемента индекса.
// Внутренний id и ключ объекта наружу не отдаются.
type Work struct {
	ID          int64     `json:"-"`
	RemoteID    string    `json:"remote_id"`
	Revision    int64     `json:"revision"`
	Deleted     bool      `json:"deleted"`
	Title       *string   `json:"title"`
	Author      *string   `json:"author"`
	Publisher   *string   `json:"publisher"`
	Description *string   `json:"description"`
	Series      *string   `json:"series"`
	Genres      []string  `json:"genres"`
	LastRead    *int64    `json:"last_read"`
	Editions    []Edition `json:"editions"`
}

// Edition — одно издание. availability и path здесь нет: это состояние устройства.
// Пустой remote_key в ответ не попадает: файла в хранилище нет.
type Edition struct {
	Format      string  `json:"format"`
	RemoteKey   *string `json:"remote_key,omitempty"`
	SizeBytes   int64   `json:"size_bytes"`
	ContentHash string  `json:"content_hash"`
	ObjectKey   *string `json:"-"`
}
