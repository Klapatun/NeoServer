package format

import (
	"path"
	"strings"
)

// Kind — формат издания и хвост имени, под которым клиент сохранит файл.
type Kind struct {
	Format string
	Ext    string
}

var exts = map[string]Kind{
	".chm":  {Format: "CHM", Ext: ".chm"},
	".doc":  {Format: "DOC", Ext: ".doc"},
	".docx": {Format: "DOCX", Ext: ".docx"},
	".djvu": {Format: "DJVU", Ext: ".djvu"},
	".epub": {Format: "EPUB", Ext: ".epub"},
	".fb2":  {Format: "FB2", Ext: ".fb2"},
	".fb3":  {Format: "FB3", Ext: ".fb3"},
	".html": {Format: "HTML", Ext: ".html"},
	".htm":  {Format: "HTML", Ext: ".html"},
	".mobi": {Format: "MOBI", Ext: ".mobi"},
	".azw":  {Format: "MOBI", Ext: ".mobi"},
	".pdb":  {Format: "PDB", Ext: ".pdb"},
	".pdf":  {Format: "PDF", Ext: ".pdf"},
	".prc":  {Format: "PRC", Ext: ".prc"},
	".rtf":  {Format: "RTF", Ext: ".rtf"},
	".txt":  {Format: "TXT", Ext: ".txt"},
}

// Detect определяет формат по имени файла.
// Составной хвост .fb2.zip проверяется раньше обычного расширения.
// .htm сохраняется как HTML с хвостом .html, .azw — как MOBI с хвостом .mobi.
func Detect(filename string) (Kind, bool) {
	name := strings.ReplaceAll(filename, "\\", "/")
	name = strings.ToLower(path.Base(name))
	if name == "." || name == "" || name == "/" {
		return Kind{}, false
	}
	if strings.HasSuffix(name, ".fb2.zip") {
		return Kind{Format: "FB2ZIP", Ext: ".fb2.zip"}, true
	}
	dot := strings.LastIndex(name, ".")
	if dot < 0 {
		return Kind{}, false
	}
	kind, ok := exts[name[dot:]]
	return kind, ok
}

// ObjectKey — относительный путь в бакете: два первых символа хеша, слеш, весь хеш.
func ObjectKey(contentHash string) string {
	return contentHash[:2] + "/" + contentHash
}
