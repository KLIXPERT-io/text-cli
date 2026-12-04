package compliance

import (
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/KLIXPERT-io/text-cli/internal/textproc"
)

// Scan runs every pattern of the policy over the document: the free, offline
// layer. It needs no key and makes no call, which is what lets it gate CI.
func Scan(d *textproc.Doc, p Policy) []Finding {
	if d == nil || d.Text == "" {
		return nil
	}
	text := d.Text
	var out []Finding
	for _, c := range p.Checks {
		var hits []Finding
		for _, pt := range c.Patterns {
			for _, loc := range pt.re.FindAllStringIndex(text, -1) {
				start, end := loc[0], loc[1]
				if start == end || !wordBounded(text, start, end) || negated(text, start) {
					continue
				}
				hits = append(hits, newFinding(c, pt.Risk, SourcePattern, sentenceAt(d, start), start, end, text))
			}
		}
		out = append(out, dropOverlaps(hits)...)
	}
	sortFindings(out)
	return out
}

// wordBounded reports whether a match starts and ends on a word boundary,
// so "heilt" does not fire inside "Heiltherapie". It is done here rather than
// with \b because Go's \b is ASCII-only: to it "ä" is not a word character,
// and "\bÄrzte" would never match after a space. An edge that is not itself a
// letter or digit ("100 %") needs no boundary.
func wordBounded(text string, start, end int) bool {
	first, _ := utf8.DecodeRuneInString(text[start:])
	if isWordRune(first) && start > 0 {
		prev, _ := utf8.DecodeLastRuneInString(text[:start])
		if isWordRune(prev) {
			return false
		}
	}
	last, _ := utf8.DecodeLastRuneInString(text[:end])
	if isWordRune(last) && end < len(text) {
		next, _ := utf8.DecodeRuneInString(text[end:])
		if isWordRune(next) {
			return false
		}
	}
	return true
}

func isWordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }

// negators are the words that turn a flagged phrase into its opposite:
// "nicht garantiert", "keine Garantie", "nicht ohne Risiko".
var negators = map[string]bool{
	"nicht": true, "nie": true, "niemals": true, "kein": true, "keine": true,
	"keinen": true, "keinem": true, "keiner": true, "keinesfalls": true,
}

// negated reports whether the word right before offset is a negator. One word
// of lookbehind is deliberately all there is: it catches the common
// construction and cannot misfire across a clause.
func negated(text string, offset int) bool {
	i := offset
	for i > 0 {
		r, size := utf8.DecodeLastRuneInString(text[:i])
		if !unicode.IsSpace(r) {
			break
		}
		i -= size
	}
	end := i
	for i > 0 {
		r, size := utf8.DecodeLastRuneInString(text[:i])
		if !isWordRune(r) {
			break
		}
		i -= size
	}
	return negators[strings.ToLower(text[i:end])]
}

// sentenceAt returns the 1-based index of the sentence containing offset, or 0
// when it falls between sentences.
func sentenceAt(d *textproc.Doc, offset int) int {
	ss := d.Sentences
	i := sort.Search(len(ss), func(i int) bool { return ss[i].End > offset })
	if i < len(ss) && ss[i].Start <= offset {
		return i + 1
	}
	return 0
}

// dropOverlaps keeps one hit per overlapping run within a check: two patterns
// of one check matching "garantierter Erfolg" and "garantiert" are one
// finding, not two. The higher risk wins, then the longer span, because the
// longer pattern is the more specific one.
func dropOverlaps(hits []Finding) []Finding {
	if len(hits) < 2 {
		return hits
	}
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].Start != hits[j].Start {
			return hits[i].Start < hits[j].Start
		}
		return hits[i].End > hits[j].End
	})
	out := hits[:1]
	for _, h := range hits[1:] {
		last := &out[len(out)-1]
		if h.Start >= last.End {
			out = append(out, h)
			continue
		}
		if riskRank[h.Risk] > riskRank[last.Risk] ||
			(h.Risk == last.Risk && h.End-h.Start > last.End-last.Start) {
			*last = h
		}
	}
	return out
}
