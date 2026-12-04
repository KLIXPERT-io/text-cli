package cmd

import (
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/KLIXPERT-io/text-cli/internal/aigateway"
	"github.com/KLIXPERT-io/text-cli/internal/cache"
	"github.com/KLIXPERT-io/text-cli/internal/compliance"
	"github.com/KLIXPERT-io/text-cli/internal/errs"
	"github.com/KLIXPERT-io/text-cli/internal/lint"
	"github.com/KLIXPERT-io/text-cli/internal/output"
	"github.com/KLIXPERT-io/text-cli/internal/textproc"
	"github.com/spf13/cobra"
)

// complianceDoc is one document's review list — the unit of the JSON output,
// emitted directly for one document and as a list under data.documents for a
// batch, like lintDoc.
type complianceDoc struct {
	ID               string `json:"id"`
	Language         string `json:"language"`
	LanguageDetected bool   `json:"language_detected,omitempty"`
	Policy           string `json:"policy"`
	// Model is the decision model that was asked; empty under --offline, where
	// only the patterns ran.
	Model    string               `json:"model,omitempty"`
	Findings []compliance.Finding `json:"findings"`
	// Summary counts findings per check, Risks per risk level — the numbers a
	// review, or a CI gate, starts from.
	Summary     map[string]int `json:"summary"`
	Risks       map[string]int `json:"risks"`
	HighestRisk string         `json:"highest_risk,omitempty"`
	Total       int            `json:"total"`
	// SentencesChecked is how many sentences the model was asked about.
	SentencesChecked int `json:"sentences_checked,omitempty"`
	// Refusals counts questions the model declined; each is a check that
	// produced no answer, which a reviewer should know is not a "no".
	Refusals int `json:"refusals,omitempty"`
	// CostUSD is what this run paid the gateway for this document. Answers
	// served from cache cost nothing and add nothing.
	CostUSD float64 `json:"cost_usd,omitempty"`
	// ModelInputCapped marks a document too long for a document-scope
	// question to see whole: those questions saw its beginning.
	ModelInputCapped bool `json:"model_input_capped,omitempty"`

	text string
}

type complianceOptions struct {
	policy      string
	model       string
	offline     bool
	minRisk     string
	failOn      string
	concurrency int
	timeout     time.Duration
}

func newComplianceCmd() *cobra.Command {
	var o complianceOptions

	c := &cobra.Command{
		Use:   "compliance [text...]",
		Short: "Flag advertising copy that probably breaks a law (HWG §§ 3, 11 for German health advertising)",
		Long: `compliance reviews advertising copy against a legal policy and lists the
passages that probably need a second look — today the Heilmittelwerbegesetz
(--policy hwg): § 3, irreführende Werbung, and § 11, Werbeverbote außerhalb der
Fachkreise. Run ` + "`text compliance policies`" + ` for every check.

A finding is a risk, not a verdict. Whether "heilt Rückenschmerzen" is unlawful
depends on whether a study backs it, which no text check can see; each finding
names the provision, says why the passage is suspicious, and what to change.

Two layers, and every finding says which one found it ("source"):

  pattern  The wording guides and Abmahnungen keep naming: "garantiert",
           "ohne Nebenwirkungen", "Spezialist", "Vorher-Nachher". Free,
           offline, no key. --offline runs this layer alone.
  model    A decision model (default typesafe-ai/jev, through the Vercel AI
           Gateway) answers each check's yes/no question for every sentence,
           and once for the whole text where the check is about the page.
           It catches the implicit claim no pattern names, and a pattern hit
           it answers "no" to drops to low risk.

Spans come from this CLI's tokenizer, not from the model, so start/end are
exact byte offsets and excerpt is text[start:end], as in ` + "`text lint`" + `.
The model is asked once per sentence; answers are cached per sentence, so
re-checking an edited page pays only for the sentences that changed. Pictures
are not checked: a before/after finding means the text announces them.

The key comes from $AI_GATEWAY_API_KEY or ` + "`text config set ai_gateway.api_key`" + `.

Examples:
  text compliance --url https://praxis.example/behandlungen --output text
  text compliance --file landingpage.md --min-risk medium
  text compliance --file landingpage.md --offline --fail-on high      # CI, no key
  text compliance --file landingpage.md --output csv > review.csv
  text compliance --model typesafe-ai/jev-1.14.0 --file page.md       # pin a version`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runCompliance(cmd, args, o)
		},
	}
	f := c.Flags()
	f.StringVar(&o.policy, "policy", "", "policy to check against: "+strings.Join(compliance.Names(), "|")+" (default: the only one registered)")
	f.StringVar(&o.model, "model", "", "decision model on the AI Gateway (default: config compliance.model, else "+compliance.DefaultModel+")")
	f.BoolVar(&o.offline, "offline", false, "run the free pattern layer only: no model, no key, no cost")
	f.StringVar(&o.minRisk, "min-risk", string(compliance.RiskLow), "lowest risk to report: "+strings.Join(compliance.Risks(), "|"))
	f.StringVar(&o.failOn, "fail-on", "", "exit non-zero when a finding at or above this risk is reported: "+strings.Join(compliance.Risks(), "|")+" (CI gating)")
	f.IntVar(&o.concurrency, "concurrency", compliance.DefaultConcurrency, "model calls in flight at once")
	f.DurationVar(&o.timeout, "timeout", aigateway.DefaultTimeout, "per-request timeout")
	c.AddCommand(newCompliancePoliciesCmd())
	return c
}

func runCompliance(cmd *cobra.Command, args []string, o complianceOptions) error {
	s := getState(cmd)

	minRisk, ok := compliance.ParseRisk(o.minRisk)
	if !ok {
		return errs.Newf(errs.CodeInvalidArgs, "unknown risk: %q", o.minRisk).
			WithHint("Use --min-risk " + strings.Join(compliance.Risks(), ", ") + ".")
	}
	var failOn compliance.Risk
	if strings.TrimSpace(o.failOn) != "" {
		if failOn, ok = compliance.ParseRisk(o.failOn); !ok {
			return errs.Newf(errs.CodeInvalidArgs, "unknown risk: %q", o.failOn).
				WithHint("Use --fail-on " + strings.Join(compliance.Risks(), ", ") + ".")
		}
	}
	policy, err := resolvePolicy(o.policy)
	if err != nil {
		return err
	}

	// The key is checked before the input is read: a missing credential is
	// the same answer for every document, and reading a URL first would pay
	// for a scrape the run cannot use.
	var decider compliance.Decider
	if !o.offline {
		key := aigateway.ResolveKey(s.Cfg.AIGateway.APIKey)
		if err := aigateway.RequireKey(key); err != nil {
			e := err.(*errs.E)
			return e.WithHint(e.Hint + " Or run only the free pattern layer with --offline.")
		}
		client := aigateway.New(key, s.Cfg.AIGateway.BaseURL)
		client.SetTimeout(o.timeout)
		decider = compliance.NewGatewayDecider(client, firstNonEmpty(o.model, s.Cfg.Compliance.Model))
	}

	items, err := s.LoadInput(cmd.Context(), args)
	if err != nil {
		return err
	}

	var store *complianceCache
	if decider != nil && s.Cache != nil && !s.NoCache {
		store = &complianceCache{store: s.Cache, ttl: s.TTLFor(s.Cfg.ComplianceTTL()), read: !s.Refresh}
	}
	opts := compliance.Options{Decider: decider, Concurrency: o.concurrency}
	if store != nil {
		opts.Cache = store
	}

	lang := s.Language()
	docs := make([]complianceDoc, 0, len(items))
	rows := []output.Row{}
	records := []any{}
	var (
		calls, hits int
		truncated   bool
		gated       int
	)
	for _, it := range items {
		d, err := textproc.Analyze(it.Text, lang)
		if err != nil {
			return rdDocumentErr(err, it.ID, len(items))
		}
		// Checked per document, as lint resolves its rules: a JSONL batch may
		// mix languages, and German patterns on English copy find nothing and
		// would read as a clean bill.
		if !policy.Supports(d.Language) {
			return rdDocumentErr(errs.Newf(errs.CodeUnsupportedLanguage,
				"policy %q is written for %s, and the document is %q", policy.Name, strings.Join(policy.Languages, ", "), d.Language).
				WithHint("If the language was misdetected, force it with --lang "+policy.Languages[0]+"."), it.ID, len(items))
		}
		rep, err := compliance.Assess(cmd.Context(), d, policy, opts)
		if err != nil {
			return rdDocumentErr(err, it.ID, len(items))
		}
		findings := compliance.FilterRisk(rep.Findings, minRisk)

		doc := complianceDoc{
			ID:               it.ID,
			Language:         string(d.Language),
			LanguageDetected: d.Detected,
			Policy:           policy.Name,
			Findings:         findings,
			Summary:          compliance.Summary(findings),
			Risks:            compliance.RiskCounts(findings),
			HighestRisk:      string(compliance.Highest(findings)),
			Total:            len(findings),
			SentencesChecked: rep.SentencesAsked,
			Refusals:         rep.Refusals,
			CostUSD:          roundCost(rep.Cost),
			ModelInputCapped: rep.DocumentCapped,
			text:             d.Text,
		}
		if decider != nil {
			doc.Model = decider.Model()
		}
		docs = append(docs, doc)
		for _, f := range findings {
			rows = append(rows, complianceRow(it.ID, f, lintExcerptWidth))
			records = append(records, rdWithFields(complianceRow(it.ID, f, 0), it.Fields))
			if failOn != "" && f.Risk.AtLeast(failOn) {
				gated++
			}
		}
		calls += rep.Calls
		hits += rep.CacheHits
		truncated = truncated || it.Truncated
	}

	var data any = map[string]any{"documents": docs}
	if len(docs) == 1 {
		data = docs[0]
	}
	if err := emitResult(cmd, emitOpts{
		Data:    data,
		Meta:    complianceMeta(docs, decider, calls, hits, store, truncated),
		Columns: complianceColumns(),
		Rows:    rows,
		Records: records,
		Text:    func(w io.Writer) error { return writeComplianceText(w, docs) },
	}); err != nil {
		return err
	}

	// After the output, as in lint: CI wants the findings and the exit code.
	if gated > 0 {
		return errs.Newf(errs.CodeGeneric, "%d finding(s) at or above %s risk", gated, failOn).
			WithHint("Review them, raise --fail-on, or drop it.")
	}
	return nil
}

// resolvePolicy turns --policy into a registered policy. An empty name is the
// only policy while there is one; with several, naming one is a legal choice
// the user has to make.
func resolvePolicy(name string) (compliance.Policy, error) {
	known := strings.Join(compliance.Names(), ", ")
	if strings.TrimSpace(name) == "" {
		name = compliance.Default()
		if name == "" {
			return compliance.Policy{}, errs.New(errs.CodeInvalidArgs, "no --policy given").
				WithHint("Choose one of: " + known + ". Run `text compliance policies` for what each checks.")
		}
	}
	p, ok := compliance.Get(name)
	if !ok {
		return compliance.Policy{}, errs.Newf(errs.CodeInvalidArgs, "unknown policy: %q", name).
			WithHint("Known policies: " + known + ". Run `text compliance policies` for what each checks.")
	}
	return p, nil
}

// complianceCache adapts the disk cache to compliance.Cache. It remembers the
// oldest entry it served, for the meta block, and serialises writes: Store
// records whether it has printed its first-use hint in a plain field, and the
// model layer writes from several goroutines.
type complianceCache struct {
	store *cache.Store
	ttl   time.Duration
	// read is false under --refresh: answers are written, never served.
	read bool

	mu     sync.Mutex
	oldest *cache.Entry
}

func (c *complianceCache) Get(key string) ([]byte, bool) {
	if !c.read {
		return nil, false
	}
	e, err := c.store.Get(key)
	if err != nil || e == nil {
		return nil, false
	}
	c.mu.Lock()
	if c.oldest == nil || e.CachedAt.Before(c.oldest.CachedAt) {
		c.oldest = e
	}
	c.mu.Unlock()
	return e.Payload, true
}

func (c *complianceCache) Put(key string, payload []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	_ = c.store.Put(key, payload, c.ttl)
}

// complianceMeta summarises the run. "cached" means the whole answer came from
// cache: a run that paid for even one sentence is not cached, or the cost it
// reports would be hidden.
func complianceMeta(docs []complianceDoc, decider compliance.Decider, calls, hits int, store *complianceCache, truncated bool) output.Meta {
	m := output.Meta{Documents: len(docs), APICalls: calls, Truncated: truncated}
	if decider != nil {
		m.Provider = "ai-gateway"
	}
	if calls == 0 && hits > 0 && store != nil && store.oldest != nil {
		m.Cached = true
		m.CachedAt = store.oldest.CachedAt.Format(time.RFC3339)
		sec := int(store.oldest.Remaining().Seconds())
		m.TTLRemainingSec = &sec
	}
	if len(docs) == 0 {
		return m
	}
	lang, detected := docs[0].Language, docs[0].LanguageDetected
	for _, d := range docs[1:] {
		if d.Language != lang {
			return m
		}
		detected = detected && d.LanguageDetected
	}
	m.Language = lang
	m.LanguageDetected = detected
	return m
}

// roundCost keeps a sub-cent cost readable without rounding it to zero.
func roundCost(v float64) float64 {
	return float64(int64(v*1e6+0.5)) / 1e6
}

func complianceColumns() []string {
	return []string{"doc_id", "check", "law", "risk", "source", "probability", "sentence", "start", "end", "excerpt", "message"}
}

// complianceRow builds one finding row. maxExcerpt <= 0 keeps the excerpt
// whole, for the machine-facing NDJSON, for the reason lintRow does.
func complianceRow(id string, f compliance.Finding, maxExcerpt int) output.Row {
	excerpt := f.Excerpt
	if maxExcerpt > 0 {
		excerpt = lint.Shorten(excerpt, maxExcerpt)
	}
	row := output.Row{
		"doc_id":   id,
		"check":    f.Check,
		"law":      f.Law,
		"risk":     string(f.Risk),
		"source":   f.Source,
		"sentence": f.Sentence,
		"start":    f.Start,
		"end":      f.End,
		"excerpt":  excerpt,
		"message":  f.Message,
	}
	if f.Probability != nil {
		row["probability"] = *f.Probability
	}
	return row
}

// writeComplianceText groups by check, and orders the checks by their highest
// risk: a reviewer reads why a provision matters once, then fixes every
// passage it applies to, and starts with the Abmahnung-shaped ones.
func writeComplianceText(w io.Writer, docs []complianceDoc) error {
	p := func(format string, a ...any) error {
		_, err := fmt.Fprintf(w, format, a...)
		return err
	}
	for i, d := range docs {
		if i > 0 {
			if err := p("\n"); err != nil {
				return err
			}
		}
		if len(docs) > 1 {
			if err := p("# %s\n", d.ID); err != nil {
				return err
			}
		}
		lines := newLineIndex(d.text)
		for gi, g := range groupByCheck(d.Findings) {
			if gi > 0 {
				if err := p("\n"); err != nil {
					return err
				}
			}
			head := g[0]
			if err := p("%s — %s (%s)\n  %s\n", head.Law, head.Title, head.Check, head.Message); err != nil {
				return err
			}
			if head.Suggestion != "" {
				if err := p("  → %s\n", head.Suggestion); err != nil {
					return err
				}
			}
			for _, f := range g {
				where, excerpt := "document", ""
				if f.End > f.Start {
					where = fmt.Sprintf("L%d", lines.at(f.Start))
					excerpt = "„" + lint.Shorten(f.Excerpt, 80) + "“  "
				}
				source := f.Source
				if f.Probability != nil {
					source = fmt.Sprintf("%s, p=%.2f", source, *f.Probability)
				}
				if err := p("  %-6s %-5s %s[%s]\n", strings.ToUpper(string(f.Risk)), where, excerpt, source); err != nil {
					return err
				}
			}
		}
		if len(d.Findings) > 0 {
			if err := p("\n"); err != nil {
				return err
			}
		}
		if err := p("%s\n", complianceFooter(d)); err != nil {
			return err
		}
	}
	return nil
}

// groupByCheck splits findings into one group per check, each in document
// order, with the groups ordered by their highest risk and then by where
// they first occur.
func groupByCheck(fs []compliance.Finding) [][]compliance.Finding {
	index := map[string]int{}
	var groups [][]compliance.Finding
	for _, f := range fs {
		i, ok := index[f.Check]
		if !ok {
			i = len(groups)
			index[f.Check] = i
			groups = append(groups, nil)
		}
		groups[i] = append(groups[i], f)
	}
	sort.SliceStable(groups, func(a, b int) bool {
		return riskOrder(compliance.Highest(groups[a])) > riskOrder(compliance.Highest(groups[b]))
	})
	return groups
}

func complianceFooter(d complianceDoc) string {
	parts := []string{fmt.Sprintf("%d finding(s): %d high, %d medium, %d low",
		d.Total, d.Risks[string(compliance.RiskHigh)], d.Risks[string(compliance.RiskMedium)], d.Risks[string(compliance.RiskLow)])}
	if d.Model == "" {
		parts = append(parts, "patterns only (--offline)")
	} else {
		parts = append(parts, fmt.Sprintf("model %s on %d sentence(s)", d.Model, d.SentencesChecked))
	}
	if d.Refusals > 0 {
		parts = append(parts, fmt.Sprintf("%d question(s) declined", d.Refusals))
	}
	if d.CostUSD > 0 {
		parts = append(parts, fmt.Sprintf("$%.4f", d.CostUSD))
	}
	return strings.Join(parts, " · ")
}

func riskOrder(r compliance.Risk) int {
	switch r {
	case compliance.RiskHigh:
		return 3
	case compliance.RiskMedium:
		return 2
	case compliance.RiskLow:
		return 1
	}
	return 0
}

// ---------------------------------------------------------------------------
// `text compliance policies`
// ---------------------------------------------------------------------------

type complianceCheckInfo struct {
	ID       string `json:"id"`
	Law      string `json:"law"`
	Title    string `json:"title"`
	Scope    string `json:"scope"`
	Patterns int    `json:"patterns"`
}

type compliancePolicyInfo struct {
	Name        string                `json:"name"`
	Title       string                `json:"title"`
	Description string                `json:"description"`
	Languages   []string              `json:"languages"`
	Checks      []complianceCheckInfo `json:"checks"`
}

func newCompliancePoliciesCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "policies",
		Aliases: []string{"list"},
		Short:   "List every registered policy and its checks",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var (
				infos   []compliancePolicyInfo
				rows    []output.Row
				records []any
			)
			for _, p := range compliance.All() {
				info := compliancePolicyInfo{Name: p.Name, Title: p.Title, Description: p.Description, Languages: p.Languages}
				for _, c := range p.Checks {
					ci := complianceCheckInfo{ID: c.ID, Law: c.Law, Title: c.Title, Scope: string(c.Scope), Patterns: len(c.Patterns)}
					info.Checks = append(info.Checks, ci)
					row := output.Row{"policy": p.Name, "check": ci.ID, "law": ci.Law, "title": ci.Title, "scope": ci.Scope, "patterns": ci.Patterns}
					rows = append(rows, row)
					records = append(records, row)
				}
				infos = append(infos, info)
			}
			return emitResult(cmd, emitOpts{
				Data:    map[string]any{"policies": infos},
				Meta:    output.Meta{},
				Columns: []string{"policy", "check", "law", "title", "scope", "patterns"},
				Rows:    rows,
				Records: records,
				Text: func(w io.Writer) error {
					for _, p := range infos {
						if _, err := fmt.Fprintf(w, "%s  [%s]  %s\n", p.Name, strings.Join(p.Languages, ","), p.Title); err != nil {
							return err
						}
						for _, c := range p.Checks {
							if _, err := fmt.Fprintf(w, "  %-12s %-9s %s — %s\n", c.ID, c.Scope, c.Law, c.Title); err != nil {
								return err
							}
						}
					}
					return nil
				},
			})
		},
	}
}
