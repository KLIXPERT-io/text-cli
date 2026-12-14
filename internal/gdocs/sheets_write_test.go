package gdocs

import (
	"context"
	"strconv"
	"strings"
	"testing"

	"github.com/KLIXPERT-io/text-cli/internal/errs"
	sheets "google.golang.org/api/sheets/v4"
)

// writeSheets is a spreadsheet with something to write over: copy on the
// first sheet, a formula, a repeated word, and a second sheet so that an
// unnamed target is ambiguous.
func writeSheets() *sheetServer {
	return &sheetServer{
		title:    "Anzeigen",
		replaced: -1,
		props: []*sheets.SheetProperties{
			{SheetId: 0, Title: "Texte", SheetType: "GRID"},
			{SheetId: 77, Title: "Archiv", SheetType: "GRID"},
			{SheetId: 5, Title: "Lookup", SheetType: "GRID", Hidden: true},
		},
		grids: map[string]*sheets.GridData{
			"Texte": grid(0, 0,
				[]string{"Headline", "Beschreibung", "Länge"},
				[]string{"Augenlasern ohne Wartezeit", "Termine diese Woche.", "=LEN(A2)|26"},
				[]string{"Grauer Star", "Die Inanspruchnahme der Leistung.", "=LEN(A3)|11"},
			),
			"Archiv": grid(0, 0, []string{"Augenlasern ab 999 €"}),
			"Lookup": grid(0, 0, []string{"Augenlasern"}),
		},
	}
}

func TestSetCell(t *testing.T) {
	tests := []struct {
		name    string
		req     SetRequest
		wantErr errs.Code
		// wantWrite is the range the update was sent to; "" means no write.
		wantWrite string
		wantPrev  string
		wantInput string
	}{
		{
			name:      "the sheet in the cell names the target",
			req:       SetRequest{Cell: "Texte!B2", Value: "Termine ab Montag."},
			wantWrite: "'Texte'!B2",
			wantPrev:  "Termine diese Woche.",
			wantInput: "RAW",
		},
		{
			name:      "--sheet and a bare cell",
			req:       SetRequest{Sheet: "Texte", Cell: "b2", Value: "x"},
			wantWrite: "'Texte'!B2",
			wantPrev:  "Termine diese Woche.",
			wantInput: "RAW",
		},
		{
			name:      "a matching --expect lets the write through",
			req:       SetRequest{Cell: "Texte!B2", Value: "x", Expect: "Termine diese Woche.", ExpectSet: true},
			wantWrite: "'Texte'!B2",
			wantPrev:  "Termine diese Woche.",
			wantInput: "RAW",
		},
		{
			name:      "--input user parses like the Sheets UI",
			req:       SetRequest{Cell: "Texte!B2", Value: "=1+1", Input: InputUser},
			wantWrite: "'Texte'!B2",
			wantPrev:  "Termine diese Woche.",
			wantInput: "USER_ENTERED",
		},
		{
			// The compare-and-set: the edit was computed against text the
			// cell no longer holds.
			name:    "a stale --expect is refused before writing",
			req:     SetRequest{Cell: "Texte!B2", Value: "x", Expect: "Termine nächste Woche.", ExpectSet: true},
			wantErr: errs.CodeInvalidArgs,
		},
		{
			name:    "--expect empty refuses a cell that holds something",
			req:     SetRequest{Cell: "Texte!B2", Value: "x", Expect: "", ExpectSet: true},
			wantErr: errs.CodeInvalidArgs,
		},
		{
			name:    "a formula is not overwritten by default",
			req:     SetRequest{Cell: "Texte!C2", Value: "26"},
			wantErr: errs.CodeInvalidArgs,
		},
		{
			name:      "--overwrite-formula opts in",
			req:       SetRequest{Cell: "Texte!C2", Value: "26", OverwriteFormula: true},
			wantWrite: "'Texte'!C2",
			wantPrev:  "26",
			wantInput: "RAW",
		},
		{
			// Two sheets of cells: writing to the first because it is first
			// would edit the wrong table.
			name:    "an unnamed sheet is refused when there are several",
			req:     SetRequest{Cell: "B2", Value: "x"},
			wantErr: errs.CodeInvalidArgs,
		},
		{
			name:      "a hidden sheet named explicitly is written",
			req:       SetRequest{Sheet: "Lookup", Cell: "A1", Value: "x"},
			wantWrite: "'Lookup'!A1",
			wantPrev:  "Augenlasern",
			wantInput: "RAW",
		},
		{
			name:    "a range is not a cell",
			req:     SetRequest{Cell: "Texte!B2:B3", Value: "x"},
			wantErr: errs.CodeInvalidArgs,
		},
		{
			name:    "--sheet and a cell on another sheet contradict",
			req:     SetRequest{Sheet: "Archiv", Cell: "Texte!B2", Value: "x"},
			wantErr: errs.CodeInvalidArgs,
		},
		{
			name:    "an unknown input mode",
			req:     SetRequest{Cell: "Texte!B2", Value: "x", Input: "formula"},
			wantErr: errs.CodeInvalidArgs,
		},
		{
			name:     "a dry run reads and does not write",
			req:      SetRequest{Cell: "Texte!B2", Value: "x", DryRun: true},
			wantPrev: "Termine diese Woche.",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := writeSheets()
			c := openSheets(t, s)
			res, err := c.SetCell(context.Background(), sheetID, tc.req)
			if tc.wantErr != "" {
				var e *errs.E
				if !asE(err, &e) || e.Code != tc.wantErr {
					t.Fatalf("error = %v, want code %s", err, tc.wantErr)
				}
				if e.Hint == "" {
					t.Error("error carries no hint")
				}
				if len(s.writes) != 0 {
					t.Fatalf("a refused set wrote: %+v", s.writes)
				}
				return
			}
			if err != nil {
				t.Fatalf("SetCell: %v", err)
			}
			if res.Previous == nil || *res.Previous != tc.wantPrev {
				t.Errorf("previous = %v, want %q", res.Previous, tc.wantPrev)
			}
			if tc.wantWrite == "" {
				if len(s.writes) != 0 || res.Applied {
					t.Fatalf("dry run wrote: %+v", s.writes)
				}
				return
			}
			if len(s.writes) != 1 || s.writes[0].kind != "update" {
				t.Fatalf("writes = %+v, want one update", s.writes)
			}
			w := s.writes[0]
			if !strings.HasSuffix(w.path, "/values/"+tc.wantWrite) {
				t.Errorf("update path = %s, want range %s", w.path, tc.wantWrite)
			}
			if w.valueInput != tc.wantInput {
				t.Errorf("valueInputOption = %q, want %q", w.valueInput, tc.wantInput)
			}
			if vals, _ := w.body["values"].([]any); len(vals) != 1 || len(vals[0].([]any)) != 1 || vals[0].([]any)[0] != tc.req.Value {
				t.Errorf("values sent = %v, want exactly [[%q]]", w.body["values"], tc.req.Value)
			}
			if !res.Applied || res.APICalls != 3 {
				t.Errorf("result = %+v", res)
			}
		})
	}
}

func TestReplaceCells(t *testing.T) {
	tests := []struct {
		name      string
		req       SheetReplaceRequest
		replaced  int
		wantErr   errs.Code
		wantCount int
		wantCells string
		// wantScope is the scope of each findReplace request sent.
		wantScope []string
		wantWarn  bool
	}{
		{
			name:      "a unique match on the visible sheets",
			req:       SheetReplaceRequest{Find: "Inanspruchnahme", Replace: "Nutzung"},
			wantCount: 1,
			wantCells: "'Texte'!B3",
			wantScope: []string{"sheet 0", "sheet 77"},
		},
		{
			// "Augenlasern" is on both visible sheets and on the hidden one;
			// the hidden one is not searched and not counted.
			name:    "an ambiguous match is refused and the cells are named",
			req:     SheetReplaceRequest{Find: "augenlasern", Replace: "Lasik"},
			wantErr: errs.CodeInvalidArgs,
		},
		{
			name:      "--all replaces every match on the visible sheets",
			req:       SheetReplaceRequest{Find: "augenlasern", Replace: "Lasik", All: true},
			wantCount: 2,
			wantCells: "'Texte'!A2,'Archiv'!A1",
			wantScope: []string{"sheet 0", "sheet 77"},
		},
		{
			name:      "--sheet narrows the search",
			req:       SheetReplaceRequest{Find: "Augenlasern", Replace: "Lasik", Sheet: "Archiv"},
			wantCount: 1,
			wantCells: "'Archiv'!A1",
			wantScope: []string{"sheet 77"},
		},
		{
			name:      "a range naming its sheet narrows to its cells",
			req:       SheetReplaceRequest{Find: "Augenlasern", Replace: "Lasik", Range: "Texte!A2:A3"},
			wantCount: 1,
			wantCells: "'Texte'!A2",
			wantScope: []string{"range 0 r1-3 c0-1"},
		},
		{
			name:    "a bare range on several sheets is refused",
			req:     SheetReplaceRequest{Find: "Augenlasern", Replace: "Lasik", Range: "A2:A3"},
			wantErr: errs.CodeInvalidArgs,
		},
		{
			// LEN shows 26 and 11; a find for "26" must not rewrite a formula.
			name:    "formulas are not searched",
			req:     SheetReplaceRequest{Find: "26", Replace: "27"},
			wantErr: errs.CodeNotFound,
		},
		{
			name:    "no match is not_found",
			req:     SheetReplaceRequest{Find: "Katarakt", Replace: "x"},
			wantErr: errs.CodeNotFound,
		},
		{
			name:      "--entire-cell matches whole values only",
			req:       SheetReplaceRequest{Find: "grauer star", Replace: "Katarakt", EntireCell: true},
			wantCount: 1,
			wantCells: "'Texte'!A3",
			wantScope: []string{"sheet 0", "sheet 77"},
		},
		{
			name:    "--match-case makes a lower-case find miss",
			req:     SheetReplaceRequest{Find: "grauer star", Replace: "x", MatchCase: true},
			wantErr: errs.CodeNotFound,
		},
		{
			// The race this API cannot refuse is reported, not hidden.
			name:      "a different count from the API is a warning",
			req:       SheetReplaceRequest{Find: "Inanspruchnahme", Replace: "Nutzung"},
			replaced:  0,
			wantCount: 0,
			wantCells: "'Texte'!B3",
			wantScope: []string{"sheet 0", "sheet 77"},
			wantWarn:  true,
		},
		{
			name:      "a dry run counts and does not write",
			req:       SheetReplaceRequest{Find: "Inanspruchnahme", Replace: "Nutzung", DryRun: true},
			wantCount: 1,
			wantCells: "'Texte'!B3",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := writeSheets()
			if tc.wantWarn {
				s.replaced = tc.replaced
			}
			c := openSheets(t, s)
			res, err := c.ReplaceCells(context.Background(), sheetID, tc.req)
			if tc.wantErr != "" {
				var e *errs.E
				if !asE(err, &e) || e.Code != tc.wantErr {
					t.Fatalf("error = %v, want code %s", err, tc.wantErr)
				}
				if len(s.writes) != 0 {
					t.Fatalf("a refused replace wrote: %+v", s.writes)
				}
				return
			}
			if err != nil {
				t.Fatalf("ReplaceCells: %v", err)
			}
			if res.Occurrences != tc.wantCount {
				t.Errorf("occurrences = %d, want %d", res.Occurrences, tc.wantCount)
			}
			if got := strings.Join(res.Cells, ","); got != tc.wantCells {
				t.Errorf("cells = %s, want %s", got, tc.wantCells)
			}
			if (res.Warning != "") != tc.wantWarn {
				t.Errorf("warning = %q, want present=%v", res.Warning, tc.wantWarn)
			}
			if tc.req.DryRun {
				if len(s.writes) != 0 || res.Applied {
					t.Fatalf("dry run wrote: %+v", s.writes)
				}
				return
			}
			if len(s.writes) != 1 || s.writes[0].kind != "batchUpdate" {
				t.Fatalf("writes = %+v, want one batchUpdate", s.writes)
			}
			var scopes []string
			for _, rq := range s.writes[0].body["requests"].([]any) {
				fr := rq.(map[string]any)["findReplace"].(map[string]any)
				if fr["includeFormulas"] == true || fr["allSheets"] == true || fr["searchByRegex"] == true {
					t.Errorf("findReplace widened its scope: %v", fr)
				}
				if fr["find"] != tc.req.Find || fr["replacement"] != tc.req.Replace {
					t.Errorf("findReplace = %v", fr)
				}
				if rg, ok := fr["range"].(map[string]any); ok {
					scopes = append(scopes, gridScope(rg))
					continue
				}
				id, ok := fr["sheetId"]
				if !ok {
					t.Fatalf("findReplace without a scope (sheet id 0 dropped by omitempty?): %v", fr)
				}
				scopes = append(scopes, "sheet "+jsonInt(id))
			}
			if strings.Join(scopes, ";") != strings.Join(tc.wantScope, ";") {
				t.Errorf("scopes = %v, want %v", scopes, tc.wantScope)
			}
		})
	}
}

func gridScope(rg map[string]any) string {
	id, ok := rg["sheetId"]
	if !ok {
		return "range without sheetId"
	}
	return "range " + jsonInt(id) + " r" + jsonInt(rg["startRowIndex"]) + "-" + jsonInt(rg["endRowIndex"]) +
		" c" + jsonInt(rg["startColumnIndex"]) + "-" + jsonInt(rg["endColumnIndex"])
}

func jsonInt(v any) string {
	switch n := v.(type) {
	case nil:
		return "0"
	case float64:
		return strconv.FormatFloat(n, 'f', -1, 64)
	}
	return "?"
}

func TestAppendRow(t *testing.T) {
	tests := []struct {
		name      string
		req       AppendRequest
		wantErr   errs.Code
		wantPath  string
		wantInput string
	}{
		{
			name:      "a row goes after the table of the named sheet",
			req:       AppendRequest{Sheet: "Texte", Values: []string{"Neu", "=nicht rechnen"}},
			wantPath:  "/values/'Texte':append",
			wantInput: "RAW",
		},
		{
			name:    "an unnamed sheet is refused when there are several",
			req:     AppendRequest{Values: []string{"Neu"}},
			wantErr: errs.CodeInvalidArgs,
		},
		{
			name:    "an empty row is refused",
			req:     AppendRequest{Sheet: "Texte", Values: []string{" ", ""}},
			wantErr: errs.CodeInvalidArgs,
		},
		{
			name: "a dry run resolves the sheet and does not write",
			req:  AppendRequest{Sheet: "Texte", Values: []string{"Neu"}, DryRun: true},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := writeSheets()
			c := openSheets(t, s)
			res, err := c.AppendRow(context.Background(), sheetID, tc.req)
			if tc.wantErr != "" {
				var e *errs.E
				if !asE(err, &e) || e.Code != tc.wantErr {
					t.Fatalf("error = %v, want code %s", err, tc.wantErr)
				}
				if len(s.writes) != 0 {
					t.Fatalf("a refused append wrote: %+v", s.writes)
				}
				return
			}
			if err != nil {
				t.Fatalf("AppendRow: %v", err)
			}
			if tc.req.DryRun {
				if len(s.writes) != 0 || res.Applied {
					t.Fatalf("dry run wrote: %+v", s.writes)
				}
				return
			}
			if len(s.writes) != 1 || s.writes[0].kind != "append" {
				t.Fatalf("writes = %+v, want one append", s.writes)
			}
			if !strings.HasSuffix(s.writes[0].path, tc.wantPath) {
				t.Errorf("path = %s, want suffix %s", s.writes[0].path, tc.wantPath)
			}
			if s.writes[0].valueInput != tc.wantInput {
				t.Errorf("valueInputOption = %q, want %q", s.writes[0].valueInput, tc.wantInput)
			}
			if !res.Applied || res.UpdatedCells != 2 || res.Range != "Texte!A3:B3" {
				t.Errorf("result = %+v", res)
			}
		})
	}
}

func TestA1Helpers(t *testing.T) {
	names := map[int64]string{0: "A", 25: "Z", 26: "AA", 701: "ZZ", 702: "AAA"}
	for col, want := range names {
		if got := columnName(col); got != want {
			t.Errorf("columnName(%d) = %s, want %s", col, got, want)
		}
		if got := columnIndex(want); got != col {
			t.Errorf("columnIndex(%s) = %d, want %d", want, got, col)
		}
	}

	tests := []struct {
		in             string
		sr, er, sc, ec int64
		wantErr        bool
	}{
		{in: "B2", sr: 1, er: 2, sc: 1, ec: 2},
		{in: "B2:D40", sr: 1, er: 40, sc: 1, ec: 4},
		{in: "A:C", sr: 0, er: 0, sc: 0, ec: 3},
		{in: "2:5", sr: 1, er: 5, sc: 0, ec: 0},
		{in: "B2:B", sr: 1, er: 0, sc: 1, ec: 2},
		{in: "D4:B2", wantErr: true},
		{in: "B2:", wantErr: true},
		{in: "Texte", wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.in, func(t *testing.T) {
			gr, err := parseGridRange(tc.in)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("parseGridRange(%q) = %+v, want an error", tc.in, gr)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseGridRange(%q): %v", tc.in, err)
			}
			if gr.StartRowIndex != tc.sr || gr.EndRowIndex != tc.er || gr.StartColumnIndex != tc.sc || gr.EndColumnIndex != tc.ec {
				t.Fatalf("parseGridRange(%q) = rows %d-%d cols %d-%d", tc.in, gr.StartRowIndex, gr.EndRowIndex, gr.StartColumnIndex, gr.EndColumnIndex)
			}
		})
	}
}
