package gdocs

import (
	"context"
	"regexp"
	"strconv"
	"strings"

	"github.com/KLIXPERT-io/text-cli/internal/errs"
	"google.golang.org/api/googleapi"
	sheets "google.golang.org/api/sheets/v4"
)

// A Google Sheet is read through the Sheets API and commented on through the
// same Drive resource as a document, so everything in this file is the one part
// that differs: what a spreadsheet URL looks like, and how a grid of cells
// becomes markdown the rest of the CLI can measure.

// Spreadsheet is one Google Sheet, reduced to what this CLI needs.
//
// Content is markdown for the reason Document.Content is: the strip pass reads
// a table row as a sentence, so `text sheets read` and `text readability --url
// <sheet>` agree to the byte.
type Spreadsheet struct {
	SpreadsheetID string `json:"spreadsheet_id"`
	Title         string `json:"title"`
	URL           string `json:"url"`
	// Range is the A1 range that was asked for, when one was.
	Range string `json:"range,omitempty"`
	// Content is the cells that were read, as one markdown table per sheet.
	Content string `json:"content"`
	// Sheets lists every sheet in the spreadsheet, read or not, so a caller can
	// see what --sheet would accept without a second command.
	Sheets []Sheet `json:"sheets"`
}

// Sheet is one sheet (tab) of a spreadsheet.
type Sheet struct {
	SheetID int64  `json:"sheet_id"`
	Title   string `json:"title"`
	Index   int    `json:"index"`
	// Type is GRID for a sheet of cells and OBJECT for a sheet that holds only
	// a chart. An OBJECT sheet has no cells and is never read.
	Type   string `json:"type,omitempty"`
	Hidden bool   `json:"hidden,omitempty"`
	// Read reports whether this sheet's cells are in Content.
	Read bool `json:"read"`
	// Rows and Columns are the size of the table that was rendered: rows with
	// at least one value, columns up to the last one that holds a value.
	Rows    int `json:"rows"`
	Columns int `json:"columns"`
}

// sheetURLPattern pulls the id out of a spreadsheet URL: /spreadsheets/d/<id>/edit
// and /spreadsheets/u/0/d/<id>. The length floor matters here: a sheet
// published to the web lives at /spreadsheets/d/e/<publish-key>/pubhtml, where
// "e" is not an id, the publish key is not a file id either, and the page is
// public — so the generic scraper is the backend that can actually read it.
var sheetURLPattern = regexp.MustCompile(`/spreadsheets/(?:u/\d+/)?d/([a-zA-Z0-9_-]{16,})`)

// nonSheetWorkspaceURL matches the sibling Workspace apps, so a document gets
// an answer about Docs rather than "not a valid spreadsheet id".
var nonSheetWorkspaceURL = regexp.MustCompile(`/(document|presentation|forms|drawings)/`)

// ParseSheetID resolves a spreadsheet id from a URL or a bare id.
//
// The #gid=… fragment of a pasted URL is ignored on purpose: the browser adds it
// for whichever tab happened to be open, so honouring it would make the result
// depend on where the user last clicked. --sheet is the explicit way to pick one.
func ParseSheetID(raw string) (string, error) {
	v := strings.TrimSpace(raw)
	if v == "" {
		return "", errs.New(errs.CodeInvalidArgs, "no spreadsheet given").
			WithHint("Pass a spreadsheet URL or id: text sheets read https://docs.google.com/spreadsheets/d/<id>/edit.")
	}
	if m := nonSheetWorkspaceURL.FindStringSubmatch(v); m != nil {
		if m[1] == "document" {
			return "", errs.New(errs.CodeInvalidArgs, "that is a Google Doc, not a Google Sheet").
				WithHint("Use text docs for documents: text docs read " + v + ".")
		}
		kind := map[string]string{
			"presentation": "Google Slides deck",
			"forms":        "Google Form",
			"drawings":     "Google Drawing",
		}[m[1]]
		return "", errs.Newf(errs.CodeInvalidArgs, "that is a %s, not a Google Sheet", kind).
			WithHint("text sheets only works with Google Sheets (docs.google.com/spreadsheets/...).")
	}
	if strings.Contains(v, "/spreadsheets/d/e/") {
		return "", errs.New(errs.CodeInvalidArgs, "that is a published copy of a spreadsheet, not the spreadsheet").
			WithHint("A /d/e/… URL is public and has no file id. Analyse it as a web page (text readability --url <it>), or pass the spreadsheet's own edit URL.")
	}
	if m := sheetURLPattern.FindStringSubmatch(v); m != nil {
		return m[1], nil
	}
	if strings.Contains(v, "://") || strings.Contains(v, "/") {
		return "", errs.Newf(errs.CodeInvalidArgs, "not a Google Sheets URL: %q", raw).
			WithHint("A spreadsheet URL looks like https://docs.google.com/spreadsheets/d/<id>/edit.")
	}
	if !docIDPattern.MatchString(v) {
		return "", errs.Newf(errs.CodeInvalidArgs, "not a spreadsheet id: %q", raw).
			WithHint("Pass the id from the spreadsheet URL (the part after /d/), or the whole URL.")
	}
	return v, nil
}

// IsSheetURL reports whether a URL is a Google Sheet this package can read.
//
// Like IsDocURL it backs the fetch registry's URL routing, so it claims only
// what the Sheets API can open: a published /d/e/ copy is left to the scraper.
func IsSheetURL(raw string) bool {
	v := strings.TrimSpace(raw)
	if !strings.Contains(v, "docs.google.com") {
		return false
	}
	return sheetURLPattern.MatchString(v)
}

// SheetURL is the canonical address of a spreadsheet.
func SheetURL(id string) string {
	return "https://docs.google.com/spreadsheets/d/" + id + "/edit"
}

// ReadSheetOptions selects what to read.
type ReadSheetOptions struct {
	// Sheet reads one sheet, named by its title or its numeric sheet id (the
	// gid in the URL). Empty reads every visible sheet.
	Sheet string
	// Range is an A1 range, e.g. "B2:D40" or "Budget!A:C". Without a sheet
	// name it applies to Sheet, or to the first sheet when Sheet is empty.
	Range string
	// IncludeHidden reads hidden sheets too. They are skipped by default
	// because a hidden sheet is almost always lookup tables and helper
	// formulas, which are not text anybody wrote to be read.
	IncludeHidden bool
}

// sheetMetaFields is the field mask for the first call: the sheet list, no
// cells. Asking for it separately is what lets --sheet resolve a title or a gid
// and skip hidden and chart sheets without downloading their cells first.
const sheetMetaFields = "spreadsheetId,properties(title),sheets(properties(sheetId,title,index,sheetType,hidden))"

// sheetDataFields is the field mask for the second call: only what a cell
// shows. formattedValue is the text in the cell as a person sees it — the
// number with its currency, the date in the sheet's locale, the result of a
// formula rather than the formula — which is the only one of a cell's values
// that is prose.
const sheetDataFields = "sheets(properties(sheetId),data(startRow,startColumn,rowData(values(formattedValue))))"

// ReadSheet fetches a spreadsheet and renders its cells as markdown tables.
//
// It costs two calls: the sheet list, then the cells of the sheets that were
// selected. The first is small, and it is what keeps a hidden sheet of ten
// thousand lookup rows from being downloaded only to be thrown away.
func (c *Client) ReadSheet(ctx context.Context, id string, o ReadSheetOptions) (*Spreadsheet, error) {
	if c.sheets == nil {
		return nil, errs.New(errs.CodeProviderUnavailable, "this client was opened for a document, not a spreadsheet").
			WithHint("This is a build problem, not a configuration one.")
	}

	meta, err := c.getSheet(ctx, id, sheetMetaFields, false)
	if err != nil {
		return nil, err
	}

	all := make([]Sheet, 0, len(meta.Sheets))
	for _, s := range meta.Sheets {
		if s == nil || s.Properties == nil {
			continue
		}
		p := s.Properties
		all = append(all, Sheet{SheetID: p.SheetId, Title: p.Title, Index: int(p.Index), Type: p.SheetType, Hidden: p.Hidden})
	}

	selected, err := selectSheets(all, o)
	if err != nil {
		return nil, err
	}
	ranges := make([]string, 0, len(selected))
	for _, i := range selected {
		ranges = append(ranges, a1Range(all[i].Title, o.Range))
	}

	out := &Spreadsheet{
		SpreadsheetID: meta.SpreadsheetId,
		URL:           SheetURL(meta.SpreadsheetId),
		Range:         o.Range,
		Sheets:        all,
	}
	if meta.Properties != nil {
		out.Title = meta.Properties.Title
	}
	if len(ranges) == 0 {
		return out, nil
	}

	data, err := c.getSheet(ctx, id, sheetDataFields, true, ranges...)
	if err != nil {
		return nil, err
	}
	grids := map[int64][]*sheets.GridData{}
	for _, s := range data.Sheets {
		if s == nil || s.Properties == nil {
			continue
		}
		grids[s.Properties.SheetId] = append(grids[s.Properties.SheetId], s.Data...)
	}

	type rendered struct {
		title string
		table string
	}
	var tables []rendered
	for _, i := range selected {
		sh := &all[i]
		sh.Read = true
		rows := gridRows(grids[sh.SheetID])
		sh.Rows = len(rows)
		if len(rows) > 0 {
			sh.Columns = len(rows[0])
			tables = append(tables, rendered{title: sh.Title, table: renderGrid(rows)})
		}
	}

	parts := make([]string, 0, len(tables))
	for _, t := range tables {
		// The sheet title is marked only when more than one sheet is in the
		// output, for the reason a document's tab title is: with one sheet the
		// heading would be text the author never wrote ("Sheet1"), and with
		// several, two tables with no boundary would read as one.
		if len(tables) > 1 && t.title != "" {
			parts = append(parts, "# "+t.title+"\n\n"+t.table)
			continue
		}
		parts = append(parts, t.table)
	}
	out.Content = strings.Join(parts, "\n\n")
	return out, nil
}

// getSheet performs one spreadsheets.get call.
func (c *Client) getSheet(ctx context.Context, id, fields string, gridData bool, ranges ...string) (*sheets.Spreadsheet, error) {
	ctx, cancel := context.WithTimeout(ctx, c.opts.EffectiveTimeout())
	defer cancel()

	call := c.sheets.Spreadsheets.Get(id).Fields(googleapi.Field(fields)).Context(ctx)
	if gridData {
		call = call.IncludeGridData(true)
	}
	if len(ranges) > 0 {
		call = call.Ranges(ranges...)
	}
	sp, err := call.Do()
	if err != nil {
		return nil, translate(err, c.acct, c.opts.Kind, c.opts.Write)
	}
	return sp, nil
}

// selectSheets returns the indexes into all of the sheets to read.
//
// Chart sheets are never read: they have no cells, and asking the API for a
// range on one is a 400. A sheet named explicitly is read even when hidden —
// naming it is the opt-in.
func selectSheets(all []Sheet, o ReadSheetOptions) ([]int, error) {
	want := strings.TrimSpace(o.Sheet)
	// A range that names its own sheet selects that sheet, and one that names
	// a different sheet from --sheet is a contradiction to report, not to
	// settle by picking one of them.
	if name, _, ok := splitA1(o.Range); ok {
		switch {
		case want == "":
			want = name
		case !sameSheet(all, want, name):
			return nil, errs.Newf(errs.CodeInvalidArgs, "--sheet %q and --range %q name different sheets", want, o.Range).
				WithHint("Drop the sheet name from --range, or drop --sheet.")
		}
	}

	if want != "" {
		for i, s := range all {
			if s.Title == want || strconv.FormatInt(s.SheetID, 10) == want {
				if s.Type == "OBJECT" {
					return nil, errs.Newf(errs.CodeInvalidArgs, "sheet %q holds only a chart and has no cells to read", s.Title).
						WithHint("Pick a sheet of cells; `text sheets read <id>` lists them in the sheets field.")
				}
				return []int{i}, nil
			}
		}
		// A title is matched exactly first, because two sheets may differ only
		// in case; a case-insensitive match is the fallback for a typed name.
		for i, s := range all {
			if strings.EqualFold(s.Title, want) && s.Type != "OBJECT" {
				return []int{i}, nil
			}
		}
		names := make([]string, 0, len(all))
		for _, s := range all {
			names = append(names, s.Title+" ("+strconv.FormatInt(s.SheetID, 10)+")")
		}
		return nil, errs.Newf(errs.CodeNotFound, "no sheet %q in this spreadsheet", want).
			WithHint("Name a sheet by its title or its gid. Sheets: " + strings.Join(names, ", ") + ".")
	}

	var out []int
	for i, s := range all {
		if s.Type == "OBJECT" || (s.Hidden && !o.IncludeHidden) {
			continue
		}
		out = append(out, i)
		// A bare range ("A1:C20") means one range on one sheet — the first
		// one, which is what the Sheets UI and the API both assume.
		if o.Range != "" {
			break
		}
	}
	return out, nil
}

// sameSheet reports whether two references — a title or a gid each — name the
// same sheet.
func sameSheet(all []Sheet, a, b string) bool {
	if a == b {
		return true
	}
	for _, s := range all {
		id := strconv.FormatInt(s.SheetID, 10)
		if (s.Title == a || id == a) && (s.Title == b || id == b) {
			return true
		}
	}
	return false
}

// splitA1 splits "Sheet name!A1:B2" into its sheet and cell parts. ok is false
// for a range that names no sheet.
func splitA1(r string) (sheet, cells string, ok bool) {
	i := strings.LastIndex(r, "!")
	if i < 0 {
		return "", r, false
	}
	sheet = r[:i]
	if len(sheet) >= 2 && strings.HasPrefix(sheet, "'") && strings.HasSuffix(sheet, "'") {
		sheet = strings.ReplaceAll(sheet[1:len(sheet)-1], "''", "'")
	}
	return sheet, r[i+1:], true
}

// a1Range builds the range one sheet is read with: the whole sheet, or the
// cells of the requested range on it.
//
// The title is always quoted. A1 notation needs quotes around a title with a
// space or punctuation in it and accepts them around any title, and a title
// such as "A1" or "Q3" would otherwise be read as a cell reference.
func a1Range(title, requested string) string {
	quoted := "'" + strings.ReplaceAll(title, "'", "''") + "'"
	if requested == "" {
		return quoted
	}
	_, cells, _ := splitA1(requested)
	return quoted + "!" + cells
}

// gridRows flattens a sheet's grid data into rows of cell text.
//
// Rows without a value are dropped and the columns are trimmed to the block
// that holds data — a sheet whose table starts in column C would otherwise
// render two empty columns in front of every row, and the trailing empty cells
// the API pads a row with would add separators that mean nothing. Every row is
// padded to the same width afterwards, because a markdown table needs it.
func gridRows(grids []*sheets.GridData) [][]string {
	var rows [][]string
	for _, g := range grids {
		if g == nil {
			continue
		}
		for _, rd := range g.RowData {
			if rd == nil {
				continue
			}
			cells := make([]string, int(g.StartColumn), int(g.StartColumn)+len(rd.Values))
			empty := true
			for _, v := range rd.Values {
				text := ""
				if v != nil {
					text = cellText(v.FormattedValue)
				}
				if text != "" {
					empty = false
				}
				cells = append(cells, text)
			}
			if !empty {
				rows = append(rows, cells)
			}
		}
	}
	if len(rows) == 0 {
		return nil
	}

	first, last := -1, -1
	for _, r := range rows {
		for i, c := range r {
			if c == "" {
				continue
			}
			if first < 0 || i < first {
				first = i
			}
			if i > last {
				last = i
			}
		}
	}
	width := last - first + 1
	out := make([][]string, 0, len(rows))
	for _, r := range rows {
		row := make([]string, width)
		for i := first; i <= last && i < len(r); i++ {
			row[i-first] = r[i]
		}
		out = append(out, row)
	}
	return out
}

// renderGrid renders rows as a pipe table with the first row as the header,
// the shape the document renderer gives a Docs table. In a spreadsheet the
// first row usually is the header, and when it is not the table still reads as
// a table rather than as broken markup.
func renderGrid(rows [][]string) string {
	var sb strings.Builder
	for i, cells := range rows {
		sb.WriteString("| " + strings.Join(cells, " | ") + " |\n")
		if i == 0 {
			sb.WriteString("|" + strings.Repeat(" --- |", len(cells)) + "\n")
		}
	}
	return strings.TrimRight(sb.String(), "\n")
}
