package gdocs

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KLIXPERT-io/text-cli/internal/errs"
	sheets "google.golang.org/api/sheets/v4"
)

const sheetID = "1BxiMVs0XRA5nFMdKvBdBZjgmUUqptlbs74OgvE2upms"

// sheetServer stands in for the Sheets API. The first call of a read asks for
// the sheet list and the second for the cells of some ranges; the server
// answers the second with the grids of the sheets those ranges name, the way
// the API does, and records the ranges so a test can see what was downloaded.
type sheetServer struct {
	t     *testing.T
	title string
	// props is the sheet list, and grids the cells per sheet title.
	props []*sheets.SheetProperties
	grids map[string]*sheets.GridData
	// status and body, when set, replace every response with a failure.
	status int
	body   string
	// ranges is what the cell call asked for; calls counts both calls.
	ranges []string
	calls  int
}

func (s *sheetServer) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.calls++
		if s.status != 0 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(s.status)
			_, _ = w.Write([]byte(s.body))
			return
		}
		if !strings.HasPrefix(r.URL.Path, "/v4/spreadsheets/") {
			s.t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		q := r.URL.Query()
		if q.Get("fields") == "" {
			s.t.Errorf("request without a field mask: %s", r.URL)
		}

		if q.Get("includeGridData") != "true" {
			out := &sheets.Spreadsheet{SpreadsheetId: sheetID, Properties: &sheets.SpreadsheetProperties{Title: s.title}}
			for _, p := range s.props {
				out.Sheets = append(out.Sheets, &sheets.Sheet{Properties: p})
			}
			writeJSON(w, out)
			return
		}

		s.ranges = q["ranges"]
		out := &sheets.Spreadsheet{}
		for _, rg := range s.ranges {
			name, _, _ := splitA1(rg)
			if name == "" {
				name = rg
			}
			name = strings.ReplaceAll(strings.Trim(name, "'"), "''", "'")
			for _, p := range s.props {
				if p.Title == name {
					sh := &sheets.Sheet{Properties: &sheets.SheetProperties{SheetId: p.SheetId}}
					if g := s.grids[name]; g != nil {
						sh.Data = []*sheets.GridData{g}
					}
					out.Sheets = append(out.Sheets, sh)
				}
			}
		}
		writeJSON(w, out)
	})
}

func openSheets(t *testing.T, s *sheetServer) *Client {
	t.Helper()
	s.t = t
	t.Setenv("TEXT_SERVICE_ACCOUNT", "")
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", "")

	key := filepath.Join(t.TempDir(), "key.json")
	if err := os.WriteFile(key, []byte(`{"type":"service_account","client_email":"`+testEmail+`","project_id":"test-project"}`), 0o600); err != nil {
		t.Fatalf("write key: %v", err)
	}
	ts := httptest.NewServer(s.handler())
	t.Cleanup(ts.Close)

	c, err := Open(context.Background(), Options{Kind: KindSpreadsheet, ServiceAccountPath: key, Endpoint: ts.URL})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return c
}

// grid builds one sheet's cells from rows of strings, starting at a cell.
func grid(startRow, startCol int64, rows ...[]string) *sheets.GridData {
	g := &sheets.GridData{StartRow: startRow, StartColumn: startCol}
	for _, r := range rows {
		rd := &sheets.RowData{}
		for _, v := range r {
			rd.Values = append(rd.Values, &sheets.CellData{FormattedValue: v})
		}
		g.RowData = append(g.RowData, rd)
	}
	return g
}

func sampleSheets() *sheetServer {
	return &sheetServer{
		title: "Redaktionsplan",
		props: []*sheets.SheetProperties{
			{SheetId: 0, Title: "Texte", Index: 0, SheetType: "GRID"},
			{SheetId: 77, Title: "Q3 Plan", Index: 1, SheetType: "GRID"},
			{SheetId: 5, Title: "Lookup", Index: 2, SheetType: "GRID", Hidden: true},
			{SheetId: 9, Title: "Chart", Index: 3, SheetType: "OBJECT"},
		},
		grids: map[string]*sheets.GridData{
			"Texte": grid(0, 0,
				[]string{"Titel", "Teaser"},
				[]string{"Augenlasern", "Die Behandlung dauert | zehn Minuten."},
			),
			"Q3 Plan": grid(0, 0, []string{"Monat", "Thema"}, []string{"Juli", "Grauer Star"}),
			"Lookup":  grid(0, 0, []string{"x", "1"}),
		},
	}
}

func TestReadSheetRendersEveryVisibleSheet(t *testing.T) {
	s := sampleSheets()
	c := openSheets(t, s)

	sp, err := c.ReadSheet(context.Background(), sheetID, ReadSheetOptions{})
	if err != nil {
		t.Fatalf("ReadSheet: %v", err)
	}
	want := "# Texte\n\n" +
		"| Titel | Teaser |\n| --- | --- |\n| Augenlasern | Die Behandlung dauert \\| zehn Minuten. |\n\n" +
		"# Q3 Plan\n\n" +
		"| Monat | Thema |\n| --- | --- |\n| Juli | Grauer Star |"
	if sp.Content != want {
		t.Fatalf("content =\n%s\nwant\n%s", sp.Content, want)
	}
	// The hidden sheet and the chart sheet are not downloaded at all: the
	// cell call names exactly the sheets that are rendered.
	if got := strings.Join(s.ranges, ","); got != "'Texte','Q3 Plan'" {
		t.Errorf("ranges = %s, want only the visible sheets of cells", got)
	}
	if s.calls != 2 {
		t.Errorf("calls = %d, want 2 (the sheet list, then the cells)", s.calls)
	}
	if sp.Title != "Redaktionsplan" || sp.URL != SheetURL(sheetID) {
		t.Errorf("title/url = %q %q", sp.Title, sp.URL)
	}
	// Every sheet is listed, read or not, so --sheet values are discoverable.
	if len(sp.Sheets) != 4 {
		t.Fatalf("sheets = %+v, want all four listed", sp.Sheets)
	}
	read := map[string]bool{}
	for _, sh := range sp.Sheets {
		read[sh.Title] = sh.Read
	}
	if !read["Texte"] || !read["Q3 Plan"] || read["Lookup"] || read["Chart"] {
		t.Errorf("read flags = %v", read)
	}
	if sp.Sheets[0].Rows != 2 || sp.Sheets[0].Columns != 2 {
		t.Errorf("size of Texte = %dx%d, want 2x2", sp.Sheets[0].Rows, sp.Sheets[0].Columns)
	}
}

func TestReadSheetSelection(t *testing.T) {
	tests := []struct {
		name       string
		opts       ReadSheetOptions
		wantRanges string
		// wantContent is a prefix: the selection is what is under test.
		wantContent string
		wantErr     errs.Code
	}{
		{
			// One sheet gets no heading: "Sheet1" is not text the author wrote.
			name:        "a sheet named by title has no synthetic heading",
			opts:        ReadSheetOptions{Sheet: "Q3 Plan"},
			wantRanges:  "'Q3 Plan'",
			wantContent: "| Monat | Thema |",
		},
		{
			name:        "a sheet named by its gid",
			opts:        ReadSheetOptions{Sheet: "77"},
			wantRanges:  "'Q3 Plan'",
			wantContent: "| Monat |",
		},
		{
			name:        "a typed title in the wrong case still matches",
			opts:        ReadSheetOptions{Sheet: "q3 plan"},
			wantRanges:  "'Q3 Plan'",
			wantContent: "| Monat |",
		},
		{
			// Naming a hidden sheet is the opt-in to reading it.
			name:        "a hidden sheet named explicitly is read",
			opts:        ReadSheetOptions{Sheet: "Lookup"},
			wantRanges:  "'Lookup'",
			wantContent: "| x | 1 |",
		},
		{
			name:        "include-hidden adds hidden sheets to a full read",
			opts:        ReadSheetOptions{IncludeHidden: true},
			wantRanges:  "'Texte','Q3 Plan','Lookup'",
			wantContent: "# Texte",
		},
		{
			name:        "a range that names its sheet selects it",
			opts:        ReadSheetOptions{Range: "'Q3 Plan'!A1:B5"},
			wantRanges:  "'Q3 Plan'!A1:B5",
			wantContent: "| Monat |",
		},
		{
			// A bare range is one range on the first sheet, as in the Sheets UI.
			name:        "a bare range applies to the first sheet",
			opts:        ReadSheetOptions{Range: "A1:B2"},
			wantRanges:  "'Texte'!A1:B2",
			wantContent: "| Titel |",
		},
		{
			name:        "a bare range applies to the named sheet",
			opts:        ReadSheetOptions{Sheet: "Q3 Plan", Range: "A:B"},
			wantRanges:  "'Q3 Plan'!A:B",
			wantContent: "| Monat |",
		},
		{
			name:    "--sheet and a range naming another sheet contradict",
			opts:    ReadSheetOptions{Sheet: "Texte", Range: "'Q3 Plan'!A1:B2"},
			wantErr: errs.CodeInvalidArgs,
		},
		{
			name:    "an unknown sheet is not_found",
			opts:    ReadSheetOptions{Sheet: "Q4"},
			wantErr: errs.CodeNotFound,
		},
		{
			name:    "a chart sheet has no cells to read",
			opts:    ReadSheetOptions{Sheet: "Chart"},
			wantErr: errs.CodeInvalidArgs,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := sampleSheets()
			c := openSheets(t, s)
			sp, err := c.ReadSheet(context.Background(), sheetID, tc.opts)
			if tc.wantErr != "" {
				var e *errs.E
				if !asE(err, &e) || e.Code != tc.wantErr {
					t.Fatalf("error = %v, want code %s", err, tc.wantErr)
				}
				if e.Hint == "" {
					t.Error("error carries no hint")
				}
				// A selection error is found from the sheet list alone.
				if s.calls != 1 {
					t.Errorf("calls = %d, want 1: no cells are downloaded for a bad selection", s.calls)
				}
				return
			}
			if err != nil {
				t.Fatalf("ReadSheet: %v", err)
			}
			if got := strings.Join(s.ranges, ","); got != tc.wantRanges {
				t.Errorf("ranges = %s, want %s", got, tc.wantRanges)
			}
			if !strings.HasPrefix(sp.Content, tc.wantContent) {
				t.Errorf("content = %q, want prefix %q", sp.Content, tc.wantContent)
			}
		})
	}
}

func TestGridRowsTrimsToTheDataBlock(t *testing.T) {
	tests := []struct {
		name  string
		grids []*sheets.GridData
		want  [][]string
	}{
		{
			// A table that starts in C3 would otherwise put two empty columns
			// in front of every row.
			name:  "leading empty columns are dropped",
			grids: []*sheets.GridData{grid(2, 2, []string{"a", "b"}, []string{"c", "d"})},
			want:  [][]string{{"a", "b"}, {"c", "d"}},
		},
		{
			name:  "empty rows are dropped and short rows padded",
			grids: []*sheets.GridData{grid(0, 0, []string{"a", "b", "c"}, []string{"", ""}, []string{"d"})},
			want:  [][]string{{"a", "b", "c"}, {"d", "", ""}},
		},
		{
			name:  "trailing empty cells do not widen the table",
			grids: []*sheets.GridData{grid(0, 0, []string{"a", "", ""}, []string{"b", "", ""})},
			want:  [][]string{{"a"}, {"b"}},
		},
		{
			// A cell's line breaks and pipes cannot survive inside a markdown
			// table row, so the cell is flattened and the pipe escaped.
			name:  "multi-line cells are flattened",
			grids: []*sheets.GridData{grid(0, 0, []string{"eins\nzwei", "a|b"})},
			want:  [][]string{{"eins zwei", "a\\|b"}},
		},
		{
			name:  "a sheet with no values renders nothing",
			grids: []*sheets.GridData{grid(0, 0, []string{"", " "})},
			want:  nil,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := gridRows(tc.grids)
			if len(got) != len(tc.want) {
				t.Fatalf("rows = %q, want %q", got, tc.want)
			}
			for i := range got {
				if strings.Join(got[i], "¦") != strings.Join(tc.want[i], "¦") {
					t.Fatalf("row %d = %q, want %q", i, got[i], tc.want[i])
				}
			}
		})
	}
}

func TestReadSheetNotFoundAsksForASpreadsheetShare(t *testing.T) {
	s := sampleSheets()
	s.status = http.StatusNotFound
	s.body = `{"error":{"code":404,"message":"Requested entity was not found.","status":"NOT_FOUND"}}`
	c := openSheets(t, s)

	_, err := c.ReadSheet(context.Background(), sheetID, ReadSheetOptions{})
	var e *errs.E
	if !asE(err, &e) || e.Code != errs.CodeNotFound {
		t.Fatalf("error = %v, want not_found", err)
	}
	for _, want := range []string{"spreadsheet", testEmail, "Google Sheets", "Viewer"} {
		if !strings.Contains(e.Message+" "+e.Hint, want) {
			t.Errorf("error %q / hint %q does not mention %q", e.Message, e.Hint, want)
		}
	}
}

func TestReadSheetAPIDisabledNamesTheSheetsAPI(t *testing.T) {
	s := sampleSheets()
	s.status = http.StatusForbidden
	s.body = `{"error":{"code":403,"message":"Google Sheets API has not been used in project 123 before or it is disabled.","status":"PERMISSION_DENIED"}}`
	c := openSheets(t, s)

	_, err := c.ReadSheet(context.Background(), sheetID, ReadSheetOptions{})
	var e *errs.E
	if !asE(err, &e) || e.Code != errs.CodeAuthDenied {
		t.Fatalf("error = %v, want auth_denied", err)
	}
	if !strings.Contains(e.Hint, "sheets.googleapis.com") {
		t.Errorf("hint = %q, want the Sheets API console page", e.Hint)
	}
}

func TestParseSheetID(t *testing.T) {
	tests := []struct {
		name    string
		in      string
		want    string
		wantErr errs.Code
	}{
		{name: "a bare id passes through", in: sheetID, want: sheetID},
		{name: "the edit URL people copy", in: "https://docs.google.com/spreadsheets/d/" + sheetID + "/edit", want: sheetID},
		// The gid is whichever tab was open when the URL was copied; it does
		// not select anything.
		{name: "an edit URL with a gid fragment", in: "https://docs.google.com/spreadsheets/d/" + sheetID + "/edit#gid=77", want: sheetID},
		{name: "the multi-account URL form", in: "https://docs.google.com/spreadsheets/u/1/d/" + sheetID + "/edit", want: sheetID},
		{name: "a document is pointed at text docs", in: "https://docs.google.com/document/d/" + sheetID + "/edit", wantErr: errs.CodeInvalidArgs},
		{name: "a slide deck is rejected by name", in: "https://docs.google.com/presentation/d/" + sheetID + "/edit", wantErr: errs.CodeInvalidArgs},
		{name: "a published copy has no file id", in: "https://docs.google.com/spreadsheets/d/e/2PACX-1vQabcdefghijklmnop/pubhtml", wantErr: errs.CodeInvalidArgs},
		{name: "empty input", in: " ", wantErr: errs.CodeInvalidArgs},
		{name: "a word is not an id", in: "budget", wantErr: errs.CodeInvalidArgs},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseSheetID(tc.in)
			if tc.wantErr != "" {
				var e *errs.E
				if !asE(err, &e) || e.Code != tc.wantErr {
					t.Fatalf("ParseSheetID(%q) = %q, %v; want code %s", tc.in, got, err, tc.wantErr)
				}
				if e.Hint == "" {
					t.Error("error carries no hint")
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("ParseSheetID(%q) = %q, %v; want %q", tc.in, got, err, tc.want)
			}
		})
	}
}

func TestParseDocIDPointsASpreadsheetAtTextSheets(t *testing.T) {
	_, err := ParseDocID("https://docs.google.com/spreadsheets/d/" + sheetID + "/edit")
	var e *errs.E
	if !asE(err, &e) || !strings.Contains(e.Hint, "text sheets") {
		t.Fatalf("error = %v, want a hint naming text sheets", err)
	}
}

func TestIsSheetURL(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want bool
	}{
		{name: "a spreadsheet URL is claimed", in: "https://docs.google.com/spreadsheets/d/" + sheetID + "/edit#gid=0", want: true},
		{name: "the multi-account form is claimed", in: "https://docs.google.com/spreadsheets/u/0/d/" + sheetID + "/edit", want: true},
		// A published copy is a public web page with no file id: the scraper
		// can read it and the Sheets API cannot.
		{name: "a published copy is left to the scraper", in: "https://docs.google.com/spreadsheets/d/e/2PACX-1vQabcdefghijklmnop/pubhtml", want: false},
		{name: "a document is not claimed", in: "https://docs.google.com/document/d/" + sheetID + "/edit", want: false},
		{name: "an ordinary page is not claimed", in: "https://example.com/spreadsheets/d/" + sheetID, want: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsSheetURL(tc.in); got != tc.want {
				t.Fatalf("IsSheetURL(%q) = %v, want %v", tc.in, got, tc.want)
			}
		})
	}
}

func TestDocumentClientRefusesASpreadsheetRead(t *testing.T) {
	// A client holds one content API's token. Reading a spreadsheet through a
	// document client is a wiring bug and must say so, not panic.
	c, _ := open(t, &server{doc: sampleDoc()}, Options{})
	_, err := c.ReadSheet(context.Background(), sheetID, ReadSheetOptions{})
	var e *errs.E
	if !asE(err, &e) || e.Code != errs.CodeProviderUnavailable {
		t.Fatalf("error = %v, want provider_unavailable", err)
	}
}
