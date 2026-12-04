// Package compliance checks advertising copy against a legal policy — today
// the German Heilmittelwerbegesetz (hwg.go) — and reports the passages that
// probably need a second look.
//
// "Probably" is the whole design. Whether a claim is unlawful usually turns on
// facts no text check can see: § 3 HWG forbids attributing an effect a
// treatment does not have, and whether it has it is a question for a study,
// not for a parser. So a finding is a risk with the law it relates to, never a
// verdict, and the output says which paragraph to check rather than that the
// text is illegal.
//
// Two layers produce findings, and they are built to disagree usefully:
//
//   - Patterns (scan.go) are the free, offline layer: the wording that the
//     guides and the Abmahnungen keep naming — "garantiert", "ohne
//     Nebenwirkungen", "heilt". They catch the obvious in CI without a key,
//     and they know nothing about context.
//   - A decision model (assess.go) answers each check's yes/no question for
//     every sentence, through the Vercel AI Gateway. It catches the implicit
//     claim no pattern names, and it is what downgrades the pattern hit in
//     "Wir garantieren Ihnen einen Termin innerhalb einer Woche".
//
// Either way the span comes from this CLI's tokenizer, never from a model: a
// decision model answers with a probability, so there is no quote to search
// for and no offset to trust. Excerpt is exactly text[Start:End], the
// invariant internal/lint documents and every consumer of these offsets
// relies on.
//
// Policies register themselves like lint rules do: adding one is a file with a
// Register call, never a switch in the command.
package compliance

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/KLIXPERT-io/text-cli/internal/textproc"
)

// AnyLanguage marks a policy as language-agnostic.
const AnyLanguage = "*"

// Risk is how likely a finding is to be a real problem. Three levels, because
// "look at this", "fix this" and "fix this first" are the three things a
// reviewer does with a list; more would only move the argument to the scale.
type Risk string

const (
	RiskLow    Risk = "low"
	RiskMedium Risk = "medium"
	RiskHigh   Risk = "high"
)

var riskRank = map[Risk]int{RiskLow: 1, RiskMedium: 2, RiskHigh: 3}

// Risks returns the levels in ascending order, the order help text lists them.
func Risks() []string { return []string{string(RiskLow), string(RiskMedium), string(RiskHigh)} }

// ParseRisk resolves a risk name case-insensitively.
func ParseRisk(s string) (Risk, bool) {
	r := Risk(strings.ToLower(strings.TrimSpace(s)))
	_, ok := riskRank[r]
	return r, ok
}

// AtLeast reports whether r is at least as severe as min.
func (r Risk) AtLeast(min Risk) bool { return riskRank[r] >= riskRank[min] }

func maxRisk(a, b Risk) Risk {
	if riskRank[b] > riskRank[a] {
		return b
	}
	return a
}

// Probability bands for a model answer. 0.5 is the natural floor — below it
// the model thinks "no" is more likely than "yes" — and the two upper bands
// split what remains so that "high" means the model is close to certain.
const (
	minReported = 0.5
	minMedium   = 0.65
	minHigh     = 0.85
)

// RiskFor maps a model's yes-probability to a risk, and reports false for a
// probability too low to report at all.
func RiskFor(p float64) (Risk, bool) {
	switch {
	case p >= minHigh:
		return RiskHigh, true
	case p >= minMedium:
		return RiskMedium, true
	case p >= minReported:
		return RiskLow, true
	}
	return "", false
}

// Scope is what a check's question is asked about.
type Scope string

const (
	// ScopeSentence asks the question once per sentence; a finding spans the
	// sentence (or, for a pattern hit, the matched phrase).
	ScopeSentence Scope = "sentence"
	// ScopeDocument asks once about the whole text: whether advertising is
	// disguised as information, or aimed at children, is a property of the
	// page and not of any one sentence in it.
	ScopeDocument Scope = "document"
)

// Pattern is one deterministic wording a check flags. Expr is matched
// case-insensitively and must match whole words — the scanner enforces the
// word boundaries, because Go's \b is ASCII-only and would treat "ä" as a
// boundary.
type Pattern struct {
	Expr string
	Risk Risk
	re   *regexp.Regexp
}

// Check is one thing a policy looks for, tied to the provision it comes from.
type Check struct {
	// ID is the stable identifier used in JSON output and in the summary,
	// derived from the provision ("hwg-3-2a" is § 3 Satz 2 Nr. 2 Buchst. a).
	ID string
	// Law is the provision, spelled the way a lawyer would cite it.
	Law string
	// Title is the short human name.
	Title string
	Scope Scope
	// Question is what the decision model is asked, phrased so that "yes"
	// means "this is a risk". It is English on purpose: it is an instruction
	// to a model, not text a user reads.
	Question string
	// Message explains the finding and Suggestion says what to do. Both are
	// in the policy's language, because they are what a reviewer reads.
	Message    string
	Suggestion string
	Patterns   []Pattern
}

// Policy is a named set of checks.
type Policy struct {
	Name        string
	Title       string
	Description string
	// Languages the policy's patterns and messages are written for.
	Languages []string
	// Context completes "The input is …" for every question: what kind of
	// text the model is looking at.
	Context string
	Checks  []Check
}

// Supports reports whether the policy applies to the given language.
func (p Policy) Supports(lang textproc.Language) bool {
	for _, l := range p.Languages {
		if l == AnyLanguage || l == string(lang) {
			return true
		}
	}
	return false
}

// Check returns the check with the given id.
func (p Policy) Check(id string) (Check, bool) {
	for _, c := range p.Checks {
		if c.ID == id {
			return c, true
		}
	}
	return Check{}, false
}

var (
	mu       sync.RWMutex
	registry = map[string]Policy{}
)

// Register adds a policy. It compiles every pattern and panics on anything
// malformed — an empty question, a duplicate check id, a pattern that does
// not compile — which can only be a programming error and only ever at init
// time, where a test catches it before a user does.
func Register(p Policy) {
	mu.Lock()
	defer mu.Unlock()
	name := strings.ToLower(strings.TrimSpace(p.Name))
	if name == "" {
		panic("compliance: policy needs a name")
	}
	if _, dup := registry[name]; dup {
		panic("compliance: duplicate policy " + name)
	}
	if len(p.Languages) == 0 {
		panic("compliance: policy " + name + " declares no languages")
	}
	if len(p.Checks) == 0 {
		panic("compliance: policy " + name + " has no checks")
	}
	p.Name = name
	seen := map[string]bool{}
	checks := make([]Check, len(p.Checks))
	for i, c := range p.Checks {
		switch {
		case c.ID == "":
			panic(fmt.Sprintf("compliance: policy %s: check %d has no id", name, i))
		case seen[c.ID]:
			panic("compliance: duplicate check " + c.ID)
		case c.Scope != ScopeSentence && c.Scope != ScopeDocument:
			panic("compliance: check " + c.ID + " has no valid scope")
		case strings.TrimSpace(c.Question) == "", strings.TrimSpace(c.Message) == "", c.Law == "":
			panic("compliance: check " + c.ID + " needs a law, a question and a message")
		}
		seen[c.ID] = true
		pats := make([]Pattern, len(c.Patterns))
		for j, pt := range c.Patterns {
			if _, ok := riskRank[pt.Risk]; !ok {
				panic(fmt.Sprintf("compliance: check %s: pattern %q has no valid risk", c.ID, pt.Expr))
			}
			pt.re = regexp.MustCompile("(?i)" + pt.Expr)
			// Leftmost-longest, not Go's default leftmost-first: with
			// "(?:e|en)" the default stops at "unbedenkliche" in
			// "unbedenklichen", and the word-boundary check then throws the
			// match away instead of seeing the whole word.
			pt.re.Longest()
			pats[j] = pt
		}
		c.Patterns = pats
		checks[i] = c
	}
	p.Checks = checks
	registry[name] = p
}

// Get returns the named policy.
func Get(name string) (Policy, bool) {
	mu.RLock()
	defer mu.RUnlock()
	p, ok := registry[strings.ToLower(strings.TrimSpace(name))]
	return p, ok
}

// All returns every registered policy, sorted by name.
func All() []Policy {
	mu.RLock()
	defer mu.RUnlock()
	out := make([]Policy, 0, len(registry))
	for _, p := range registry {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Names returns every registered policy name, sorted.
func Names() []string {
	all := All()
	out := make([]string, len(all))
	for i, p := range all {
		out[i] = p.Name
	}
	return out
}

// Default is the policy used when none is named: the only one, while there is
// only one. With several, a policy is a legal choice the user has to make, so
// there is no default.
func Default() string {
	names := Names()
	if len(names) == 1 {
		return names[0]
	}
	return ""
}

// Finding is one passage worth a second look.
//
// Start and End are byte offsets into the analysed text and Excerpt is exactly
// text[Start:End]. A document-scope finding without a pattern hit has no
// passage to point at: it is anchored at offset 0 with sentence 0 and an empty
// excerpt, the convention internal/lint uses for the same case.
type Finding struct {
	Check string `json:"check"`
	Law   string `json:"law"`
	Title string `json:"title"`
	Risk  Risk   `json:"risk"`
	// Source is which layer found it: "pattern", "model", or "both".
	Source string `json:"source"`
	// Probability is the model's yes-probability for this check on this
	// sentence, when the model was asked. A pattern hit the model answered
	// "no" to keeps its span, drops to low, and carries the probability that
	// says why.
	Probability *float64 `json:"probability,omitempty"`
	Message     string   `json:"message"`
	Suggestion  string   `json:"suggestion,omitempty"`
	// Sentence is the 1-based sentence index, or 0 for the document.
	Sentence int    `json:"sentence"`
	Start    int    `json:"start"`
	End      int    `json:"end"`
	Excerpt  string `json:"excerpt"`
}

const (
	SourcePattern = "pattern"
	SourceModel   = "model"
	SourceBoth    = "both"
)

func newFinding(c Check, risk Risk, source string, sentence, start, end int, text string) Finding {
	return Finding{
		Check:      c.ID,
		Law:        c.Law,
		Title:      c.Title,
		Risk:       risk,
		Source:     source,
		Message:    c.Message,
		Suggestion: c.Suggestion,
		Sentence:   sentence,
		Start:      start,
		End:        end,
		Excerpt:    text[start:end],
	}
}

// FilterRisk keeps the findings at or above min.
func FilterRisk(fs []Finding, min Risk) []Finding {
	out := make([]Finding, 0, len(fs))
	for _, f := range fs {
		if f.Risk.AtLeast(min) {
			out = append(out, f)
		}
	}
	return out
}

// Summary counts findings per check — the number a review starts from.
func Summary(fs []Finding) map[string]int {
	out := map[string]int{}
	for _, f := range fs {
		out[f.Check]++
	}
	return out
}

// RiskCounts counts findings per risk level, with every level present so a
// consumer never has to treat a missing key as zero.
func RiskCounts(fs []Finding) map[string]int {
	out := map[string]int{string(RiskLow): 0, string(RiskMedium): 0, string(RiskHigh): 0}
	for _, f := range fs {
		out[string(f.Risk)]++
	}
	return out
}

// Highest returns the most severe risk among the findings, or "" for none.
func Highest(fs []Finding) Risk {
	var h Risk
	for _, f := range fs {
		h = maxRisk(h, f.Risk)
	}
	return h
}

func sortFindings(fs []Finding) {
	sort.SliceStable(fs, func(i, j int) bool {
		if fs[i].Start != fs[j].Start {
			return fs[i].Start < fs[j].Start
		}
		if fs[i].End != fs[j].End {
			return fs[i].End < fs[j].End
		}
		return fs[i].Check < fs[j].Check
	})
}
