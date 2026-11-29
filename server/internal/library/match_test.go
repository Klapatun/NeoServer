package library

import "testing"

func ptr(s string) *string { return &s }

func TestTitlesMatch(t *testing.T) {
	cases := []struct {
		name string
		a, b *string
		want bool
	}{
		{"nil vs non-empty", nil, ptr("Дюна"), true},
		{"non-empty vs nil", ptr("Дюна"), nil, true},
		{"both nil", nil, nil, true},
		{"empty vs non-empty", ptr(""), ptr("Дюна"), true},
		{"spaces vs non-empty", ptr("   "), ptr("Игра Эндера"), true},
		{"non-empty vs spaces", ptr("Дюна"), ptr("   "), true},
		{"case", ptr("Дюна"), ptr("дюна"), true},
		{"different", ptr("Дюна"), ptr("Игра Эндера"), false},
		{"yo fold", ptr("Ёлка"), ptr("елка"), true},
		{"yo fold both sides", ptr("ёлка"), ptr("Елка"), true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := titlesMatch(tc.a, tc.b); got != tc.want {
				t.Fatalf("titlesMatch(%#v, %#v) = %v", tc.a, tc.b, got)
			}
		})
	}
}

func TestTitlesMatchNilAndEmpty(t *testing.T) {
	if !titlesMatch(nil, ptr("что угодно")) {
		t.Fatal("nil db title must match any request title")
	}
	if !titlesMatch(ptr("что угодно"), nil) {
		t.Fatal("nil request title must match any db title")
	}
	if !titlesMatch(ptr(""), ptr("Дюна")) {
		t.Fatal("empty after trim must match non-empty")
	}
	if !titlesMatch(ptr("   "), ptr("x")) {
		t.Fatal("spaces-only must match any")
	}
}

func key(s string) *string { return &s }

func cand(workID int64, editionID int64, remoteID string, title *string, remoteKey *string) editionCandidate {
	return editionCandidate{
		workID:    workID,
		editionID: editionID,
		remoteID:  remoteID,
		title:     title,
		remoteKey: remoteKey,
	}
}

func TestSelectEdition(t *testing.T) {
	const (
		wA = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
		wB = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	)
	hashKey := "e1.epub"

	cases := []struct {
		name      string
		remoteID  string
		title     *string
		cands     []editionCandidate
		wantStat  string
		wantKey   string
		wantDel   *bool
		wantRemID string
	}{
		{
			name:     "no candidates",
			title:    ptr("Дюна"),
			cands:    nil,
			wantStat: StatusMissing,
		},
		{
			name:     "one unkeyed",
			title:    ptr("Дюна"),
			cands:    []editionCandidate{cand(1, 1, wA, ptr("Дюна"), nil)},
			wantStat: StatusFound,
			wantDel:  boolPtr(true),
			wantRemID: wA,
		},
		{
			name:     "one keyed",
			title:    ptr("Дюна"),
			cands:    []editionCandidate{cand(1, 1, wA, ptr("Дюна"), key(hashKey))},
			wantStat: StatusFound,
			wantKey:  hashKey,
			wantDel:  boolPtr(false),
			wantRemID: wA,
		},
		{
			name:     "two unkeyed empty title",
			title:    nil,
			cands: []editionCandidate{
				cand(1, 1, wA, ptr("Дюна"), nil),
				cand(2, 2, wB, ptr("Игра"), nil),
			},
			wantStat: StatusAmbiguous,
		},
		{
			name:     "two keyed",
			title:    ptr("Дюна"),
			cands: []editionCandidate{
				cand(1, 1, wA, ptr("Дюна"), key("e1.epub")),
				cand(2, 2, wB, ptr("Дюна"), key("e2.epub")),
			},
			wantStat: StatusAmbiguous,
		},
		{
			name:     "keyed beats unkeyed",
			title:    ptr("Дюна"),
			cands: []editionCandidate{
				cand(1, 1, wA, ptr("Дюна"), nil),
				cand(1, 2, wA, ptr("Дюна"), key(hashKey)),
			},
			wantStat: StatusFound,
			wantKey:  hashKey,
			wantDel:  boolPtr(false),
			wantRemID: wA,
		},
		{
			name:     "title filters to missing",
			title:    ptr("Дюна"),
			cands:    []editionCandidate{cand(1, 1, wA, ptr("Игра Эндера"), key(hashKey))},
			wantStat: StatusMissing,
		},
		{
			name:     "remote_id found keyed",
			remoteID: wA,
			title:    ptr("чужое"),
			cands:    []editionCandidate{cand(1, 1, wA, ptr("Дюна"), key(hashKey))},
			wantStat: StatusFound,
			wantKey:  hashKey,
			wantDel:  boolPtr(false),
			wantRemID: wA,
		},
		{
			name:     "remote_id found unkeyed",
			remoteID: wA,
			cands:    []editionCandidate{cand(1, 1, wA, ptr("Дюна"), nil)},
			wantStat: StatusFound,
			wantDel:  boolPtr(true),
			wantRemID: wA,
		},
		{
			name:     "remote_id missing in set",
			remoteID: wA,
			cands:    []editionCandidate{cand(2, 2, wB, ptr("Дюна"), key("e2.epub"))},
			wantStat: StatusMissing,
		},
		{
			name:     "wrong title two unkeyed disambiguate",
			title:    ptr("Дюна"),
			cands: []editionCandidate{
				cand(1, 1, wA, ptr("Дюна"), nil),
				cand(2, 2, wB, ptr("Игра"), nil),
			},
			wantStat: StatusFound,
			wantDel:  boolPtr(true),
			wantRemID: wA,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := selectEdition(tc.remoteID, tc.title, tc.cands)
			if got.status != tc.wantStat {
				t.Fatalf("status %q, want %q", got.status, tc.wantStat)
			}
			if tc.wantStat == StatusFound {
				if got.remoteID != tc.wantRemID {
					t.Fatalf("remote_id %q, want %q", got.remoteID, tc.wantRemID)
				}
				if got.remoteKey != tc.wantKey {
					t.Fatalf("remote_key %q, want %q", got.remoteKey, tc.wantKey)
				}
				if !deletedEqual(got.deleted, tc.wantDel) {
					t.Fatalf("deleted %#v, want %#v", got.deleted, tc.wantDel)
				}
			}
			if tc.wantStat == StatusAmbiguous || tc.wantStat == StatusMissing {
				if got.remoteID != "" || got.remoteKey != "" || got.deleted != nil {
					t.Fatalf("ambiguous/missing must not return identifiers: %+v", got)
				}
			}
		})
	}
}

func boolPtr(v bool) *bool { return &v }

func deletedEqual(got, want *bool) bool {
	if got == nil && want == nil {
		return true
	}
	if got == nil || want == nil {
		return false
	}
	return *got == *want
}