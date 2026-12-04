// Package config loads ~/.config/text-cli/config.toml and merges it with the
// flag/env/default layers.
package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

// AppDir is the directory name under the user config dir. It differs from the
// binary name ("text") on purpose — "text" is too generic for a shared
// ~/.config namespace.
const AppDir = "text-cli"

type Defaults struct {
	Output string `toml:"output"`
	// Lang is the analysis language: "auto", "en", "de", ...
	Lang string `toml:"lang"`
	// Metrics is the default --metrics selection ("auto" resolves by language).
	Metrics string `toml:"metrics"`
}

type Entities struct {
	// Provider names the entity backend, currently "google".
	Provider string `toml:"provider"`
	// ServiceAccountPath points at a Google service account key with access to
	// the Cloud Natural Language API.
	ServiceAccountPath string `toml:"service_account_path"`
	// Language forces the document language sent to the provider; empty lets
	// the provider detect it.
	Language string `toml:"language"`
}

// Firecrawl holds the credential shared by every Firecrawl-backed feature: the
// page fetcher, the research source and the data tools. It is one section
// rather than a key under each because it is one account and one quota.
type Firecrawl struct {
	APIKey string `toml:"api_key"`
	// BaseURL points at a self-hosted Firecrawl. Empty uses the public API.
	BaseURL string `toml:"base_url"`
}

// AIGateway holds the credential for the Vercel AI Gateway, which `text
// compliance` asks its decision model through. One section for the gateway
// rather than a key under compliance, for the reason Firecrawl is one section:
// it is one account and one budget, whatever feature spends it.
type AIGateway struct {
	APIKey string `toml:"api_key"`
	// BaseURL points at a proxy in front of the gateway. Empty uses the
	// public endpoint.
	BaseURL string `toml:"base_url"`
}

// Compliance names the decision model `text compliance` asks. Empty is the
// package default; pinning a version ("typesafe-ai/jev-1.14.0") keeps a
// team's results stable across a model update.
type Compliance struct {
	Model string `toml:"model"`
}

// Docs holds the credential for the Google Docs feature. It is its own section
// rather than a key under Entities because the two use different Google APIs
// and a user may well want a key scoped to one of them — but an empty value
// falls back to the entities key, since one machine usually has one credential.
type Docs struct {
	ServiceAccountPath string `toml:"service_account_path"`
}

// Fetch names the backend `text fetch` and `--url` read pages through.
type Fetch struct {
	Provider string `toml:"provider"`
}

// Research names the backend `text research` searches.
type Research struct {
	Source string `toml:"source"`
}

// Data names the catalogue `text data` asks, and the most one run may cost
// before --max-credits has to raise it. MaxCredits 0 allows free tools only.
type Data struct {
	Source     string `toml:"source"`
	MaxCredits int    `toml:"max_credits"`
}

type Cache struct {
	Dir         string `toml:"dir"`
	DefaultTTL  string `toml:"default_ttl"`
	TTLEntities string `toml:"ttl_entities"`
	TTLFetch    string `toml:"ttl_fetch"`
	TTLResearch string `toml:"ttl_research"`
	TTLData     string `toml:"ttl_data"`
	// TTLCompliance bounds how long a model's answer about one sentence is
	// reused.
	TTLCompliance string `toml:"ttl_compliance"`
}

type Logging struct {
	Verbose bool   `toml:"verbose"`
	Format  string `toml:"format"`
}

type Config struct {
	Defaults   Defaults   `toml:"defaults"`
	Entities   Entities   `toml:"entities"`
	Firecrawl  Firecrawl  `toml:"firecrawl"`
	AIGateway  AIGateway  `toml:"ai_gateway"`
	Compliance Compliance `toml:"compliance"`
	Docs       Docs       `toml:"docs"`
	Fetch      Fetch      `toml:"fetch"`
	Research   Research   `toml:"research"`
	Data       Data       `toml:"data"`
	Cache      Cache      `toml:"cache"`
	Logging    Logging    `toml:"logging"`
	AutoUpdate bool       `toml:"auto_update"`
	// Path the config was loaded from (empty if defaults).
	path string
}

// DefaultDataMaxCredits is data.max_credits until it is set. It mirrors
// data.DefaultMaxCredits rather than importing it, for the reason validOutput
// mirrors output.Valid: this package sits below the ones it configures.
const DefaultDataMaxCredits = 30

// Default returns built-in defaults.
//
// fetch.provider, research.source and data.source are deliberately empty
// rather than naming a backend: the registries resolve an unset name to their
// single registered backend, so a config written today does not pin a choice
// that a second backend would need to un-pin.
func Default() *Config {
	return &Config{
		Defaults:   Defaults{Output: "", Lang: "auto", Metrics: "auto"},
		Entities:   Entities{Provider: "google"},
		Data:       Data{MaxCredits: DefaultDataMaxCredits},
		Cache:      Cache{DefaultTTL: "24h", TTLEntities: "24h", TTLFetch: "24h", TTLResearch: "24h", TTLData: "24h", TTLCompliance: "24h"},
		Logging:    Logging{Format: "text"},
		AutoUpdate: true,
	}
}

// AutoUpdateEnabled is the single source of truth for whether the background
// auto-updater (and `text update` apply paths) may run. It returns false when
// TEXT_NO_UPDATE is set to a non-empty value other than "0"/"false"
// (case-insensitive), or when c.AutoUpdate is false. A nil *Config is treated
// as defaults (AutoUpdate=true).
func AutoUpdateEnabled(c *Config) bool {
	if v, ok := os.LookupEnv("TEXT_NO_UPDATE"); ok && v != "" {
		switch strings.ToLower(v) {
		case "0", "false":
			// explicit off-of-off: treat as not set (do not disable)
		default:
			return false
		}
	}
	if c != nil && !c.AutoUpdate {
		return false
	}
	return true
}

// DataDir returns the base directory for all persistent data (cache, update
// state). Uses os.UserConfigDir(), i.e. ~/.config/text-cli on Linux,
// ~/Library/Application Support/text-cli on macOS.
func DataDir() (string, error) {
	cfg, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(cfg, AppDir), nil
}

// Path returns the location of config.toml.
func Path() (string, error) {
	d, err := DataDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "config.toml"), nil
}

// Load reads the config file; a missing file yields defaults.
func Load() (*Config, error) {
	c := Default()
	p, err := Path()
	if err != nil {
		return c, err
	}
	c.path = p
	b, err := os.ReadFile(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return c, nil
		}
		return c, err
	}
	if _, err := toml.Decode(string(b), c); err != nil {
		return c, fmt.Errorf("decode config: %w", err)
	}
	c.path = p
	return c, nil
}

// Save writes config back to disk (mkdir -p).
func (c *Config) Save() error {
	p, err := Path()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	return toml.NewEncoder(f).Encode(c)
}

func (c *Config) LoadedPath() string { return c.path }

// TTL returns the cache default TTL parsed as a duration (24h fallback).
func (c *Config) TTL() time.Duration { return parseTTL(c.Cache.DefaultTTL, 24*time.Hour) }

// EntitiesTTL returns the cache TTL for entity analysis. Entity calls are
// billed per request, so the default is long: the same text yields the same
// entities.
func (c *Config) EntitiesTTL() time.Duration { return parseTTL(c.Cache.TTLEntities, 24*time.Hour) }

// FetchTTL returns the cache TTL for fetched pages. Scrapes are billed per
// request and a page's prose does not change hour to hour, so the default
// matches entities'. --refresh is the escape hatch for a page that did change.
func (c *Config) FetchTTL() time.Duration { return parseTTL(c.Cache.TTLFetch, 24*time.Hour) }

// ResearchTTL returns the cache TTL for literature queries. A paper's abstract
// is immutable and the index moves in days, not minutes.
func (c *Config) ResearchTTL() time.Duration { return parseTTL(c.Cache.TTLResearch, 24*time.Hour) }

// DataTTL returns the cache TTL for data-tool answers. A run is billed, and a
// company's profile or a person's roles do not change by the hour; --refresh
// buys a fresh answer when one has.
func (c *Config) DataTTL() time.Duration { return parseTTL(c.Cache.TTLData, 24*time.Hour) }

// ComplianceTTL returns the cache TTL for decision-model answers. An answer
// depends only on the model and the sentence, so it does not go stale by
// itself; the TTL is what lets a model update reach a sentence that never
// changed.
func (c *Config) ComplianceTTL() time.Duration { return parseTTL(c.Cache.TTLCompliance, 24*time.Hour) }

func parseTTL(v string, fallback time.Duration) time.Duration {
	d, err := time.ParseDuration(strings.TrimSpace(v))
	if err != nil || d <= 0 {
		return fallback
	}
	return d
}

// Get returns the value at a dotted key (e.g. "defaults.lang").
func (c *Config) Get(key string) (string, bool) {
	switch key {
	case "defaults.output":
		return c.Defaults.Output, true
	case "defaults.lang":
		return c.Defaults.Lang, true
	case "defaults.metrics":
		return c.Defaults.Metrics, true
	case "entities.provider":
		return c.Entities.Provider, true
	case "entities.service_account_path":
		return c.Entities.ServiceAccountPath, true
	case "entities.language":
		return c.Entities.Language, true
	case "firecrawl.api_key":
		return c.Firecrawl.APIKey, true
	case "firecrawl.base_url":
		return c.Firecrawl.BaseURL, true
	case "ai_gateway.api_key":
		return c.AIGateway.APIKey, true
	case "ai_gateway.base_url":
		return c.AIGateway.BaseURL, true
	case "compliance.model":
		return c.Compliance.Model, true
	case "docs.service_account_path":
		return c.Docs.ServiceAccountPath, true
	case "fetch.provider":
		return c.Fetch.Provider, true
	case "research.source":
		return c.Research.Source, true
	case "data.source":
		return c.Data.Source, true
	case "data.max_credits":
		return strconv.Itoa(c.Data.MaxCredits), true
	case "cache.dir":
		return c.Cache.Dir, true
	case "cache.default_ttl":
		return c.Cache.DefaultTTL, true
	case "cache.ttl_entities":
		return c.Cache.TTLEntities, true
	case "cache.ttl_fetch":
		return c.Cache.TTLFetch, true
	case "cache.ttl_research":
		return c.Cache.TTLResearch, true
	case "cache.ttl_data":
		return c.Cache.TTLData, true
	case "cache.ttl_compliance":
		return c.Cache.TTLCompliance, true
	case "logging.verbose":
		return fmt.Sprintf("%v", c.Logging.Verbose), true
	case "logging.format":
		return c.Logging.Format, true
	case "auto_update":
		return fmt.Sprintf("%v", c.AutoUpdate), true
	}
	return "", false
}

// Set updates a dotted key and saves.
func (c *Config) Set(key, value string) error {
	switch key {
	case "defaults.output":
		if value != "" && !validOutput(value) {
			return fmt.Errorf("defaults.output must be json, toon, ndjson, csv, table, or text")
		}
		c.Defaults.Output = value
	case "defaults.lang":
		c.Defaults.Lang = value
	case "defaults.metrics":
		c.Defaults.Metrics = value
	case "entities.provider":
		c.Entities.Provider = value
	case "entities.service_account_path":
		c.Entities.ServiceAccountPath = value
	case "entities.language":
		c.Entities.Language = value
	case "firecrawl.api_key":
		c.Firecrawl.APIKey = strings.TrimSpace(value)
	case "firecrawl.base_url":
		c.Firecrawl.BaseURL = strings.TrimSpace(value)
	case "ai_gateway.api_key":
		c.AIGateway.APIKey = strings.TrimSpace(value)
	case "ai_gateway.base_url":
		c.AIGateway.BaseURL = strings.TrimSpace(value)
	case "compliance.model":
		c.Compliance.Model = strings.TrimSpace(value)
	case "docs.service_account_path":
		c.Docs.ServiceAccountPath = value
	case "fetch.provider":
		c.Fetch.Provider = value
	case "research.source":
		c.Research.Source = value
	case "data.source":
		c.Data.Source = value
	case "data.max_credits":
		n, err := strconv.Atoi(strings.TrimSpace(value))
		if err != nil || n < 0 {
			return fmt.Errorf("data.max_credits must be a whole number of credits, 0 or more")
		}
		c.Data.MaxCredits = n
	case "cache.dir":
		c.Cache.Dir = value
	case "cache.default_ttl":
		if _, err := time.ParseDuration(value); err != nil {
			return fmt.Errorf("invalid duration: %q", value)
		}
		c.Cache.DefaultTTL = value
	case "cache.ttl_entities":
		if _, err := time.ParseDuration(value); err != nil {
			return fmt.Errorf("invalid duration: %q", value)
		}
		c.Cache.TTLEntities = value
	case "cache.ttl_fetch":
		if _, err := time.ParseDuration(value); err != nil {
			return fmt.Errorf("invalid duration: %q", value)
		}
		c.Cache.TTLFetch = value
	case "cache.ttl_research":
		if _, err := time.ParseDuration(value); err != nil {
			return fmt.Errorf("invalid duration: %q", value)
		}
		c.Cache.TTLResearch = value
	case "cache.ttl_data":
		if _, err := time.ParseDuration(value); err != nil {
			return fmt.Errorf("invalid duration: %q", value)
		}
		c.Cache.TTLData = value
	case "cache.ttl_compliance":
		if _, err := time.ParseDuration(value); err != nil {
			return fmt.Errorf("invalid duration: %q", value)
		}
		c.Cache.TTLCompliance = value
	case "logging.verbose":
		c.Logging.Verbose = value == "true" || value == "1"
	case "logging.format":
		if value != "text" && value != "json" {
			return fmt.Errorf("logging.format must be text or json")
		}
		c.Logging.Format = value
	case "auto_update":
		c.AutoUpdate = value == "true" || value == "1"
	default:
		return fmt.Errorf("unknown key: %s", key)
	}
	return c.Save()
}

// validOutput gates defaults.output. It deliberately mirrors output.Valid
// rather than calling it: internal/config must not import internal/output, and
// a format added there without being added here is a silently rejected config
// key. Keep the two in step.
func validOutput(v string) bool {
	switch v {
	case "json", "toon", "ndjson", "csv", "table", "text":
		return true
	}
	return false
}

// Keys returns the list of known keys (stable order).
func Keys() []string {
	return []string{
		"defaults.output",
		"defaults.lang",
		"defaults.metrics",
		"entities.provider",
		"entities.service_account_path",
		"entities.language",
		"firecrawl.api_key",
		"firecrawl.base_url",
		"ai_gateway.api_key",
		"ai_gateway.base_url",
		"compliance.model",
		"docs.service_account_path",
		"fetch.provider",
		"research.source",
		"data.source",
		"data.max_credits",
		"cache.dir",
		"cache.default_ttl",
		"cache.ttl_entities",
		"cache.ttl_fetch",
		"cache.ttl_research",
		"cache.ttl_data",
		"cache.ttl_compliance",
		"logging.verbose",
		"logging.format",
		"auto_update",
	}
}

// Secret reports whether a key holds a credential that must not be printed in
// full.
//
// It exists because `text config list` prints every value, and that output is
// exactly what people paste into a bug report. `text config get
// firecrawl.api_key` still returns the real value — asking for one key by name
// is deliberate, listing them all is not.
func Secret(key string) bool {
	return key == "firecrawl.api_key" || key == "ai_gateway.api_key"
}

// Redact renders a secret as a fingerprint: enough to tell two keys apart or
// confirm which one is loaded, not enough to use.
func Redact(value string) string {
	v := strings.TrimSpace(value)
	if v == "" {
		return ""
	}
	const tail = 4
	if len(v) <= tail {
		return strings.Repeat("*", len(v))
	}
	return "…" + v[len(v)-tail:]
}

// ExpandHome expands a leading ~ in paths.
func ExpandHome(p string) string {
	if !strings.HasPrefix(p, "~") {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return p
	}
	return filepath.Join(home, strings.TrimPrefix(p, "~"))
}
