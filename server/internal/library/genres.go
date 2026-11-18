package library

import "strings"

// normalizeGenres обрезает пробелы, отбрасывает пустые, приводит к нижнему
// регистру Unicode и убирает повторы, сохраняя порядок первого вхождения.
func normalizeGenres(in []string) []string {
	out := []string{}
	seen := make(map[string]struct{}, len(in))
	for _, g := range in {
		g = strings.ToLower(strings.TrimSpace(g))
		if g == "" {
			continue
		}
		if _, ok := seen[g]; ok {
			continue
		}
		seen[g] = struct{}{}
		out = append(out, g)
	}
	return out
}
