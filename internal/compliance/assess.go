package compliance

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/KLIXPERT-io/text-cli/internal/cache"
	"github.com/KLIXPERT-io/text-cli/internal/errs"
	"github.com/KLIXPERT-io/text-cli/internal/input"
	"github.com/KLIXPERT-io/text-cli/internal/textproc"
)

// Question is one yes/no question put to a decision model.
type Question struct {
	Name         string
	Instructions string
}

// Decision is a model's answer to a set of questions about one input: the
// yes-probability per question name, and the names it declined to answer.
type Decision struct {
	Yes     map[string]float64 `json:"yes"`
	Refused []string           `json:"refused,omitempty"`
	// Cost is what the call cost in US dollars. It is not cached: a cached
	// answer cost nothing.
	Cost float64 `json:"-"`
}

// Decider answers yes/no questions about an input. The gateway backend is
// GatewayDecider; the interface is what lets a test answer without a network.
type Decider interface {
	Model() string
	Decide(ctx context.Context, input string, qs []Question) (*Decision, error)
}

// Cache stores decisions between runs. A nil Cache asks every time.
type Cache interface {
	Get(key string) ([]byte, bool)
	Put(key string, payload []byte)
}

// Options configures Assess.
type Options struct {
	// Decider is the model layer. Nil runs the patterns only.
	Decider     Decider
	Cache       Cache
	Concurrency int
}

const (
	// DefaultConcurrency bounds the calls in flight. A decision model answers
	// in a fraction of a second, so a page of a hundred sentences is a few
	// seconds at eight; more mostly buys 429s.
	DefaultConcurrency = 8

	// MaxSentences refuses a document that would mean thousands of calls. A
	// web page is a few hundred sentences; a document past this is a book,
	// and checking a book sentence by sentence is a decision to make on
	// purpose, by splitting it.
	MaxSentences = 2000

	// maxDocumentInput bounds the text a document-scope question sees. A
	// decision model has a context of its own — 32k tokens for Jev, for the
	// input plus the longest question — and German prose runs at roughly four
	// bytes a token, so this stays well inside it.
	maxDocumentInput = 60_000

	// maxAttempts and maxRetryDelay bound the retry of a retriable failure
	// (429, 5xx, a timeout). One page fans out into a hundred calls; failing
	// all of them for one rate-limited call would throw away the ninety-nine
	// that already succeeded.
	maxAttempts   = 3
	maxRetryDelay = 10 * time.Second
)

// Report is the outcome of one document's assessment.
type Report struct {
	Findings []Finding
	// SentencesAsked is how many sentences were put to the model.
	SentencesAsked int
	// Calls is the number of decisions paid for; CacheHits the number served
	// from cache.
	Calls     int
	CacheHits int
	// Refusals counts questions the model declined; a declined question
	// produces no finding.
	Refusals int
	// Cost is the sum of what the calls cost, in US dollars.
	Cost float64
	// DocumentCapped marks a document longer than a document-scope question
	// can see: those questions were asked about its beginning only.
	DocumentCapped bool
}

// Assess checks one document against a policy: the patterns always, the model
// when Options.Decider is set.
func Assess(ctx context.Context, d *textproc.Doc, p Policy, o Options) (*Report, error) {
	patterns := Scan(d, p)
	rep := &Report{}
	if o.Decider == nil || d == nil || len(d.Sentences) == 0 {
		rep.Findings = patterns
		return rep, nil
	}
	if len(d.Sentences) > MaxSentences {
		return nil, errs.Newf(errs.CodeInvalidArgs, "document has %d sentences; the model check stops at %d", len(d.Sentences), MaxSentences).
			WithHint("Split the document, or run the free pattern layer alone with --offline.")
	}

	ans, err := ask(ctx, d, p, o, rep)
	if err != nil {
		return nil, err
	}
	rep.Findings = merge(d, p, patterns, ans)
	return rep, nil
}

// answers holds the model's yes-probabilities by check id: one map per
// sentence, and one for the document.
type answers struct {
	sentence []map[string]float64
	document map[string]float64
}

// job is one decision request: an input and the questions asked about it.
type job struct {
	sentence int // 0-based sentence index, or -1 for the document
	input    string
	qs       []Question
	ids      map[string]string // question name -> check id
}

func ask(ctx context.Context, d *textproc.Doc, p Policy, o Options, rep *Report) (*answers, error) {
	// The framing is short because it is repeated in every question, and a
	// decision model bills the input once per question.
	sentQs, sentIDs := questions(p, ScopeSentence, "Input: an excerpt of "+p.Context+
		". Judge only the SENTENCE; the EXCERPT only shows what it refers to. ")
	docQs, docIDs := questions(p, ScopeDocument, "Input: "+p.Context+". Judge the text as a whole. ")

	var jobs []job
	if len(sentQs) > 0 {
		for i := range d.Sentences {
			jobs = append(jobs, job{sentence: i, input: sentenceInput(d, i), qs: sentQs, ids: sentIDs})
		}
		rep.SentencesAsked = len(d.Sentences)
	}
	if len(docQs) > 0 {
		text, capped := input.CapText(d.Text, maxDocumentInput)
		rep.DocumentCapped = capped
		jobs = append(jobs, job{sentence: -1, input: text, qs: docQs, ids: docIDs})
	}

	ans := &answers{sentence: make([]map[string]float64, len(d.Sentences)), document: map[string]float64{}}
	var mu sync.Mutex
	run := func(ctx context.Context, j job) error {
		dec, cached, err := decide(ctx, o, p, j)
		if err != nil {
			return err
		}
		mu.Lock()
		defer mu.Unlock()
		if cached {
			rep.CacheHits++
		} else {
			rep.Calls++
			rep.Cost += dec.Cost
		}
		rep.Refusals += len(dec.Refused)
		byCheck := make(map[string]float64, len(dec.Yes))
		for name, prob := range dec.Yes {
			if id, ok := j.ids[name]; ok {
				byCheck[id] = clamp01(prob)
			}
		}
		if j.sentence < 0 {
			ans.document = byCheck
		} else {
			ans.sentence[j.sentence] = byCheck
		}
		return nil
	}
	if err := runJobs(ctx, jobs, o.Concurrency, run); err != nil {
		return nil, err
	}
	return ans, nil
}

// questions builds the questions of one scope, with the policy's framing in
// front of each. A question's name is its check id with dashes replaced: the
// API wants names unique, and an identifier-shaped one is the safe bet.
func questions(p Policy, scope Scope, preamble string) ([]Question, map[string]string) {
	var qs []Question
	ids := map[string]string{}
	for _, c := range p.Checks {
		if c.Scope != scope {
			continue
		}
		name := strings.ReplaceAll(c.ID, "-", "_")
		qs = append(qs, Question{Name: name, Instructions: preamble + c.Question})
		ids[name] = c.ID
	}
	return qs, ids
}

// sentenceInput frames one sentence with its neighbours. The neighbours are
// there so "Das wirkt garantiert" can be judged knowing what "das" is; the
// question tells the model to judge only the sentence.
func sentenceInput(d *textproc.Doc, i int) string {
	sent := func(k int) string {
		s := d.Sentences[k]
		return strings.TrimSpace(d.Text[s.Start:s.End])
	}
	parts := make([]string, 0, 3)
	if i > 0 {
		parts = append(parts, sent(i-1))
	}
	parts = append(parts, sent(i))
	if i+1 < len(d.Sentences) {
		parts = append(parts, sent(i+1))
	}
	return "EXCERPT:\n" + strings.Join(parts, " ") + "\n\nSENTENCE:\n" + sent(i)
}

// decide answers one job from cache, or asks the model and caches the answer.
//
// The key is the model, the policy, the questions and the input — exactly what
// the model saw, and nothing about what is done with the answer, so changing
// --min-risk re-filters a cached run instead of paying for it again. Hashing
// the questions means editing one invalidates its answers without a version
// number anybody has to remember to bump.
func decide(ctx context.Context, o Options, p Policy, j job) (*Decision, bool, error) {
	key := cache.Key("compliance", []string{
		"model=" + o.Decider.Model(),
		"policy=" + p.Name,
		"questions=" + fingerprint(j.qs),
		"input=" + j.input,
	}, "", "")

	if o.Cache != nil {
		if raw, ok := o.Cache.Get(key); ok {
			var dec Decision
			if err := json.Unmarshal(raw, &dec); err == nil && dec.Yes != nil {
				return &dec, true, nil
			}
			// A corrupt entry is not worth failing over: ask again.
		}
	}

	dec, err := decideWithRetry(ctx, o.Decider, j.input, j.qs)
	if err != nil {
		return nil, false, err
	}
	if dec.Yes == nil {
		dec.Yes = map[string]float64{}
	}
	if o.Cache != nil {
		if raw, err := json.Marshal(dec); err == nil {
			o.Cache.Put(key, raw)
		}
	}
	return dec, false, nil
}

func fingerprint(qs []Question) string {
	h := sha256.New()
	for _, q := range qs {
		h.Write([]byte(q.Name))
		h.Write([]byte{0})
		h.Write([]byte(q.Instructions))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// sleep waits out a retry delay, or returns early on cancellation. A variable
// so a test does not wait.
var sleep = func(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func decideWithRetry(ctx context.Context, dec Decider, in string, qs []Question) (*Decision, error) {
	for attempt := 1; ; attempt++ {
		res, err := dec.Decide(ctx, in, qs)
		if err == nil {
			if res == nil {
				res = &Decision{}
			}
			return res, nil
		}
		var e *errs.E
		if attempt >= maxAttempts || !errors.As(err, &e) || !e.Retriable || ctx.Err() != nil {
			return nil, err
		}
		delay := time.Duration(e.RetryAfterSec) * time.Second
		if delay <= 0 {
			delay = time.Duration(attempt) * time.Second
		}
		if delay > maxRetryDelay {
			delay = maxRetryDelay
		}
		if err := sleep(ctx, delay); err != nil {
			return nil, err
		}
	}
}

// runJobs runs the jobs on a bounded pool and returns the first error, after
// cancelling the calls still in flight: one failure that survived its retries
// means the run cannot be complete, and a partial report would read as a
// clean one.
func runJobs(ctx context.Context, jobs []job, n int, run func(context.Context, job) error) error {
	if n <= 0 {
		n = DefaultConcurrency
	}
	if n > len(jobs) {
		n = len(jobs)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	var (
		wg       sync.WaitGroup
		once     sync.Once
		firstErr error
		feed     = make(chan job)
	)
	for w := 0; w < n; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range feed {
				if err := run(ctx, j); err != nil {
					once.Do(func() {
						firstErr = err
						cancel()
					})
				}
			}
		}()
	}
send:
	for _, j := range jobs {
		select {
		case feed <- j:
		case <-ctx.Done():
			break send
		}
	}
	close(feed)
	wg.Wait()
	if firstErr != nil {
		return firstErr
	}
	// Only a failing job cancels ctx itself, so an error here is the parent
	// — Ctrl-C between two sends — and the jobs never sent must not read as
	// sentences that came back clean.
	if ctx.Err() != nil {
		return errs.New(errs.CodeGeneric, "cancelled before every sentence was checked")
	}
	return nil
}

// merge combines the pattern hits and the model's answers into one list.
//
// A pattern hit the model also answered "yes" to becomes "both" and takes the
// higher risk. A pattern hit the model answered "no" to stays — the wording is
// there and a reviewer should see it — but drops to low, with the probability
// that explains why. A sentence the model flagged and no pattern caught gets a
// finding spanning the sentence.
func merge(d *textproc.Doc, p Policy, patterns []Finding, ans *answers) []Finding {
	type slot struct {
		check    string
		sentence int // 1-based, or -1 for a document-scope check
	}
	covered := map[slot]bool{}
	out := make([]Finding, 0, len(patterns))

	for _, f := range patterns {
		c, _ := p.Check(f.Check)
		var (
			prob float64
			ok   bool
			at   = slot{f.Check, f.Sentence}
		)
		switch {
		case c.Scope == ScopeDocument:
			prob, ok = ans.document[f.Check]
			at.sentence = -1
		case f.Sentence > 0:
			prob, ok = ans.sentence[f.Sentence-1][f.Check]
		}
		if ok {
			pr := round4(prob)
			f.Probability = &pr
			if r, yes := RiskFor(prob); yes {
				f.Source = SourceBoth
				f.Risk = maxRisk(f.Risk, r)
			} else {
				f.Risk = RiskLow
			}
		}
		covered[at] = true
		out = append(out, f)
	}

	for _, c := range p.Checks {
		switch c.Scope {
		case ScopeSentence:
			for i, s := range d.Sentences {
				prob, ok := ans.sentence[i][c.ID]
				if !ok || covered[slot{c.ID, i + 1}] {
					continue
				}
				if r, yes := RiskFor(prob); yes {
					f := newFinding(c, r, SourceModel, i+1, s.Start, s.End, d.Text)
					pr := round4(prob)
					f.Probability = &pr
					out = append(out, f)
				}
			}
		case ScopeDocument:
			prob, ok := ans.document[c.ID]
			if !ok || covered[slot{c.ID, -1}] {
				continue
			}
			if r, yes := RiskFor(prob); yes {
				f := newFinding(c, r, SourceModel, 0, 0, 0, d.Text)
				pr := round4(prob)
				f.Probability = &pr
				out = append(out, f)
			}
		}
	}
	sortFindings(out)
	return out
}

func clamp01(v float64) float64 {
	switch {
	case v < 0:
		return 0
	case v > 1:
		return 1
	}
	return v
}

func round4(v float64) float64 {
	return float64(int64(v*10000+0.5)) / 10000
}
