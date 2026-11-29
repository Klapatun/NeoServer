package library

import "strings"

const (
	StatusFound     = "found"
	StatusMissing   = "missing"
	StatusAmbiguous = "ambiguous"
)

// CheckBook — одна книга в POST /editions/check.
// Пустой RemoteID — ветка без GUID. Title участвует в сверке только в этой ветке.
type CheckBook struct {
	TmpID    string
	RemoteID string
	Title    *string
	Hash     string
	Format   string
}

// CheckHit — результат сверки одного элемента. Пустые идентификаторы и nil Deleted
// в JSON не попадают: у missing и ambiguous этих полей нет.
type CheckHit struct {
	TmpID     string
	Status    string
	RemoteID  string
	RemoteKey string
	Deleted   *bool
}

type editionCandidate struct {
	workID    int64
	editionID int64
	remoteID  string
	title     *string
	remoteKey *string
}

type matchResult struct {
	status    string
	workID    int64
	editionID int64
	remoteID  string
	remoteKey string
	deleted   *bool
}

// titlesMatch сравнивает названия книги: trim, нижний регистр, затем «ё» → «е».
// Пустое название (nil, "" или одни пробелы) совпадает с любым, в том числе с непустым.
func titlesMatch(a, b *string) bool {
	fa := foldTitle(a)
	fb := foldTitle(b)
	if fa == "" || fb == "" {
		return true
	}
	return fa == fb
}

func foldTitle(s *string) string {
	if s == nil {
		return ""
	}
	return strings.ReplaceAll(strings.ToLower(strings.TrimSpace(*s)), "ё", "е")
}

func hasRemoteKey(key *string) bool {
	return key != nil && *key != ""
}

// selectEdition отбирает издание по хешу и формату, которые уже отфильтрованы в кандидатах.
// С GUID название не смотрится. Без GUID пустое название совпадает с любым кандидатом.
func selectEdition(remoteID string, title *string, cands []editionCandidate) matchResult {
	if remoteID != "" {
		for _, c := range cands {
			if c.remoteID == remoteID {
				return foundResult(c)
			}
		}
		return matchResult{status: StatusMissing}
	}
	var keyed, unkeyed []editionCandidate
	for _, c := range cands {
		if !titlesMatch(c.title, title) {
			continue
		}
		if hasRemoteKey(c.remoteKey) {
			keyed = append(keyed, c)
		} else {
			unkeyed = append(unkeyed, c)
		}
	}
	switch {
	case len(keyed) > 1:
		return matchResult{status: StatusAmbiguous}
	case len(keyed) == 1:
		return foundResult(keyed[0])
	case len(unkeyed) > 1:
		return matchResult{status: StatusAmbiguous}
	case len(unkeyed) == 1:
		return foundResult(unkeyed[0])
	default:
		return matchResult{status: StatusMissing}
	}
}

func foundResult(c editionCandidate) matchResult {
	res := matchResult{
		status:    StatusFound,
		workID:    c.workID,
		editionID: c.editionID,
		remoteID:  c.remoteID,
	}
	if hasRemoteKey(c.remoteKey) {
		res.remoteKey = *c.remoteKey
		deleted := false
		res.deleted = &deleted
		return res
	}
	deleted := true
	res.deleted = &deleted
	return res
}

// otherHasKeyed — у другого произведения уже есть издание с ключом, тем же хешем
// и форматом и совпавшим названием. Сосед без ключа живым файлом не считается.
func otherHasKeyed(remoteID string, title *string, cands []editionCandidate) bool {
	for _, c := range cands {
		if c.remoteID == remoteID || !hasRemoteKey(c.remoteKey) {
			continue
		}
		if titlesMatch(c.title, title) {
			return true
		}
	}
	return false
}
