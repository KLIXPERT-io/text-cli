package fetch

import (
	"context"
	"strings"
	"time"

	"github.com/KLIXPERT-io/text-cli/internal/errs"
	"github.com/KLIXPERT-io/text-cli/internal/gdocs"
)

// FetcherGoogleSheets is the registry name of the Google Sheets backend.
const FetcherGoogleSheets = "gsheets"

func init() {
	Register(FetcherGoogleSheets, func() (Fetcher, error) { return &gsheetsFetcher{}, nil })
}

// gsheetsFetcher reads a Google Sheet as a page.
//
// It is the spreadsheet twin of gdocsFetcher and exists for the same reason:
// copy that lives in a sheet — a content plan, ad texts, product descriptions
// one per row — is checked with `text lint --url <sheet-url>`, and the scraper
// would only ever see the Google sign-in page. It claims the URLs through
// URLMatcher because for them it is the only backend that can read anything.
type gsheetsFetcher struct {
	serviceAccount string
}

func (f *gsheetsFetcher) Name() string { return FetcherGoogleSheets }

// Handles claims Google Sheets URLs and nothing else. A sheet published to the
// web is not claimed: it is a public page with no file id, and the scraper
// reads it without a credential.
func (f *gsheetsFetcher) Handles(url string) bool { return gdocs.IsSheetURL(url) }

// SetServiceAccount receives the configured key path.
func (f *gsheetsFetcher) SetServiceAccount(path string) { f.serviceAccount = strings.TrimSpace(path) }

// CacheTTL keeps spreadsheets out of the page cache, for the reason documents
// are kept out: reading one is free, and it may be edited while it is read.
func (f *gsheetsFetcher) CacheTTL() time.Duration { return 0 }

// Fetch reads every visible sheet of one spreadsheet.
//
// The URL's #gid is not a selection — the browser writes whichever tab was
// open — so the page is the whole spreadsheet, the same text `text sheets
// read` prints. `text sheets read --sheet` is the way to analyse one sheet.
func (f *gsheetsFetcher) Fetch(ctx context.Context, url string, opts Options) (*Page, error) {
	id, err := gdocs.ParseSheetID(url)
	if err != nil {
		return nil, err
	}

	client, err := gdocs.Open(ctx, gdocs.Options{
		Kind:               gdocs.KindSpreadsheet,
		ServiceAccountPath: f.serviceAccount,
		Timeout:            opts.Timeout,
	})
	if err != nil {
		return nil, err
	}
	sp, err := client.ReadSheet(ctx, id, gdocs.ReadSheetOptions{})
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(sp.Content) == "" {
		return nil, errs.Newf(errs.CodeEmptyInput, "the spreadsheet %q has no values in its visible sheets", sp.Title).
			WithHint("An empty spreadsheet, or one whose data is on hidden sheets. Read those explicitly: text sheets read " + id + " --include-hidden --output text | text …")
	}

	page := &Page{
		URL:     sp.URL,
		Title:   sp.Title,
		Content: sp.Content,
		Fetcher: FetcherGoogleSheets,
	}
	if url != sp.URL {
		page.RequestedURL = url
	}
	return page, nil
}
