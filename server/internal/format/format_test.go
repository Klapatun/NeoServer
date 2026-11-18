package format

import (
	"strings"
	"testing"
)

func TestDetect(t *testing.T) {
	cases := []struct {
		name   string
		format string
		ext    string
		ok     bool
	}{
		{"Book.epub", "EPUB", ".epub", true},
		{`C:\books\Book.EPUB`, "EPUB", ".epub", true},
		{"a/b/Book.FB2.ZIP", "FB2ZIP", ".fb2.zip", true},
		{"notes.fb2.zip", "FB2ZIP", ".fb2.zip", true},
		{"notes.fb2", "FB2", ".fb2", true},
		{"page.htm", "HTML", ".html", true},
		{"page.html", "HTML", ".html", true},
		{"book.azw", "MOBI", ".mobi", true},
		{"book.mobi", "MOBI", ".mobi", true},
		{"x.chm", "CHM", ".chm", true},
		{"x.doc", "DOC", ".doc", true},
		{"x.docx", "DOCX", ".docx", true},
		{"x.djvu", "DJVU", ".djvu", true},
		{"x.fb3", "FB3", ".fb3", true},
		{"x.pdb", "PDB", ".pdb", true},
		{"x.pdf", "PDF", ".pdf", true},
		{"x.prc", "PRC", ".prc", true},
		{"x.rtf", "RTF", ".rtf", true},
		{"x.txt", "TXT", ".txt", true},
		{"x.zip", "", "", false},
		{"x", "", "", false},
		{"x.bin", "", "", false},
	}
	for _, tc := range cases {
		kind, ok := Detect(tc.name)
		if ok != tc.ok || kind.Format != tc.format || kind.Ext != tc.ext {
			t.Fatalf("%s: got %+v ok=%v", tc.name, kind, ok)
		}
	}
}

func TestObjectKey(t *testing.T) {
	hash := "ab12cd34" + strings.Repeat("0", 56)
	if len(hash) != 64 {
		t.Fatal(len(hash))
	}
	got := ObjectKey(hash)
	if got != "ab/"+hash {
		t.Fatalf("got %s", got)
	}
}
