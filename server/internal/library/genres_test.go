package library

import "testing"

func TestNormalizeGenres(t *testing.T) {
	got := normalizeGenres([]string{" Фэнтези ", "фэнтези", "", "  ", "Sci-Fi", "SCI-FI", "Ёжик"})
	want := []string{"фэнтези", "sci-fi", "ёжик"}
	if len(got) != len(want) {
		t.Fatalf("got %#v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %#v want %#v", got, want)
		}
	}
	if normalizeGenres(nil) == nil {
		t.Fatal("empty result must be a non-nil slice")
	}
}
