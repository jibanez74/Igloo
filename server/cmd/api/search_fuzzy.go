package main

import (
	"context"
	"strings"
	"unicode"
)

// Match resolution runs in stages, precise to broad:
// 1. AND of prefix tokens ("casino* AND royale*"), used when it matches
// anything.
// 2. Typo expansion: each token gains near-spelled terms from the entity's
// fts5vocab index.
// 3. OR of everything, the maximum-recall fallback.
// Stages 2 and 3 run only when the previous matched nothing, so the common case
// costs one count query.

// Bounds the BK-tree nodes one token's correction lookup may walk before
// settling.
const searchVocabMaxVisited = 512

// Fuzzy expansion is capped independently of the raw FTS query; prefix and OR
// matching still use every sanitized token.
const searchFuzzyMaxTypoTokens = 8

// Characters that are not letters, digits or whitespace are dropped so a user
// cannot break out of the MATCH expression with FTS5 syntax (quotes,
// parentheses, AND/OR/NEAR, column filters).
func searchTokens(raw string) []string {
	lowered := strings.ToLower(strings.TrimSpace(raw))
	if lowered == "" {
		return nil
	}

	var b strings.Builder
	b.Grow(len(lowered))
	for _, r := range lowered {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsSpace(r) {
			b.WriteRune(r)
			continue
		}
		b.WriteRune(' ')
	}
	return strings.Fields(b.String())
}

// The token is a bare prefix term (letters and digits only, per searchTokens);
// corrections come from the FTS index and are quoted prefix literals.
func renderTokenGroup(group []string) string {
	if len(group) == 1 {
		return group[0] + "*"
	}
	parts := make([]string, len(group))
	parts[0] = group[0] + "*"
	for i, correction := range group[1:] {
		parts[i+1] = `"` + correction + `"*`
	}
	return "(" + strings.Join(parts, " OR ") + ")"
}

func andPrefixQuery(groups [][]string) string {
	parts := make([]string, len(groups))
	for i, g := range groups {
		parts[i] = renderTokenGroup(g)
	}
	return strings.Join(parts, " AND ")
}

func orPrefixQuery(groups [][]string) string {
	var parts []string
	for _, g := range groups {
		parts = append(parts, g[0]+"*")
		for _, correction := range g[1:] {
			parts = append(parts, `"`+correction+`"*`)
		}
	}
	return strings.Join(parts, " OR ")
}

// Short tokens are not corrected at all: nearly everything is one edit away
// from them.
func searchTypoMaxDist(tokenLen int) int {
	switch {
	case tokenLen < 3:
		return 0
	case tokenLen > searchVocabMaxTokenRunes:
		return 0
	case tokenLen <= 5:
		return 1
	default:
		return 2
	}
}

// Optimal-string-alignment distance (adjacent transpositions included), or
// maxDist+1 as soon as it is known to exceed maxDist.
func damerauLevenshtein(ra, rb []rune, maxDist int) int {
	la, lb := len(ra), len(rb)

	if la-lb > maxDist || lb-la > maxDist {
		return maxDist + 1
	}

	// rb is a vocabulary term on every lookup, so the rows fit on the stack.
	var prev2Row, prevRow, curRow levenshteinRowBuf
	prev2 := levenshteinRow(&prev2Row, lb+1)
	prev := levenshteinRow(&prevRow, lb+1)
	cur := levenshteinRow(&curRow, lb+1)
	for j := 0; j <= lb; j++ {
		prev[j] = j
	}

	for i := 1; i <= la; i++ {
		cur[0] = i
		rowMin := cur[0]
		for j := 1; j <= lb; j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			d := min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
			if i > 1 && j > 1 && ra[i-1] == rb[j-2] && ra[i-2] == rb[j-1] {
				d = min(d, prev2[j-2]+1)
			}
			cur[j] = d
			rowMin = min(rowMin, d)
		}
		if rowMin > maxDist {
			return maxDist + 1
		}
		prev2, prev, cur = prev, cur, prev2
	}
	return prev[lb]
}

func (app *Application) resolveSearchMatch(ctx context.Context, countSQL, vocabTable, raw string) (match string, total int64, ok bool, err error) {
	tokens := searchTokens(raw)
	if len(tokens) == 0 {
		return "", 0, false, nil
	}

	groups := make([][]string, len(tokens))
	for i, t := range tokens {
		groups[i] = []string{t}
	}

	match = andPrefixQuery(groups)
	total, err = app.searchCount(ctx, countSQL, match)
	if err != nil {
		return "", 0, false, err
	}
	if total > 0 {
		return match, total, true, nil
	}

	expanded := false
	correctableTokens := 0
	var vocabIndex *searchVocabIndex
	for i, t := range tokens {
		maxDist := searchTypoMaxDist(len([]rune(t)))
		if maxDist == 0 || correctableTokens >= searchFuzzyMaxTypoTokens {
			continue
		}
		correctableTokens++

		if vocabIndex == nil {
			vocabIndex, err = app.searchVocabIndex(ctx, vocabTable)
			if err != nil {
				return "", 0, false, err
			}
		}
		corrections, _ := vocabIndex.corrections(t, maxDist, searchVocabMaxVisited)
		if len(corrections) > 0 {
			groups[i] = append(groups[i], corrections...)
			expanded = true
		}
	}
	if expanded {
		match = andPrefixQuery(groups)
		total, err = app.searchCount(ctx, countSQL, match)
		if err != nil {
			return "", 0, false, err
		}
		if total > 0 {
			return match, total, true, nil
		}
	}

	match = orPrefixQuery(groups)
	total, err = app.searchCount(ctx, countSQL, match)
	if err != nil {
		return "", 0, false, err
	}
	return match, total, true, nil
}
