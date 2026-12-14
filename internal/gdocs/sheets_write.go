package gdocs

import (
	"context"
	"regexp"
	"strconv"
	"strings"

	"github.com/KLIXPERT-io/text-cli/internal/errs"
	sheets "google.golang.org/api/sheets/v4"
)

// The Sheets write path.
//
// It follows the rules the Docs write path follows — read first, refuse an
// ambiguous match, refuse a match of nothing, a dry run that sends nothing —
// with one guarantee missing, and it is Google's to give, not this package's:
// the Sheets API has no writeControl.requiredRevisionId. A write cannot be
// pinned to the version that was read, so an edit made in the browser between
// the read and the write is overwritten rather than refused. What is left is
// narrowing that window and making it visible:
//
//   - `set` reads the one cell first and, with --expect, refuses unless it still
//     holds the value the caller computed the edit against. That is a
//     compare-and-set with a gap of one round trip, not an atomic one.
//   - `replace` counts the matches locally and reports the API's own count
//     next to it; a difference means the sheet moved in between, and the result
//     says so instead of hiding it.
//   - formulas are never rewritten by accident: `replace` does not search them
//     and `set` refuses to overwrite one without --overwrite-formula.

// Value input modes, as this CLI names them on the command line.
const (
	// InputRaw stores the text exactly as given: "=SUM(A1)" stays a string and
	// "0049" keeps its zeros. It is the default because this CLI writes copy,
	// and copy that starts with "=" or "+" must not turn into a formula.
	InputRaw = "raw"
	// InputUser parses the value as if it were typed into the Sheets UI:
	// numbers, dates and formulas become what they look like.
	InputUser = "user"
)

var valueInputModes = map[string]string{InputRaw: "RAW", InputUser: "USER_ENTERED"}

// ValidateInput checks a --input value before any client is opened.
func ValidateInput(mode string) error {
	if mode == "" {
		return nil
	}
	if _, ok := valueInputModes[mode]; !ok {
		return errs.Newf(errs.CodeInvalidArgs, "unknown input mode: %q", mode).
			WithHint("Use --input raw (store the text as given) or --input user (parse it like the Sheets UI).")
	}
	return nil
}

func valueInputOption(mode string) string {
	if v, ok := valueInputModes[mode]; ok {
		return v
	}
	return valueInputModes[InputRaw]
}

// SheetWriteResult is what a spreadsheet mutation did.
type SheetWriteResult struct {
	SpreadsheetID string `json:"spreadsheet_id"`
	// Applied is false for a dry run.
	Applied bool `json:"applied"`
	// Range is the A1 range that was (or would be) written.
	Range string `json:"range,omitempty"`
	// Occurrences is how many matches a replace changed (or would change), and
	// 1 for a set.
	Occurrences int `json:"occurrences"`
	// Cells are the A1 addresses of the cells a replace matched, so a caller
	// can check them before and after.
	Cells []string `json:"cells,omitempty"`
	// UpdatedCells is how many cells the API reports as written.
	UpdatedCells int `json:"updated_cells,omitempty"`
	// Previous is a set's cell value before the write, as the sheet showed it.
	Previous *string `json:"previous,omitempty"`
	// Warning is set when the API's count of a replace differs from the count
	// made from the read: the sheet changed in between.
	Warning string `json:"warning,omitempty"`
	URL     string `json:"url"`
	// APICalls is how many requests the operation made, for meta.
	APICalls int `json:"-"`
}

// sheetCellFields is the mask for a write's read: the shown value, and whether
// the cell holds a formula.
const sheetCellFields = "sheets(properties(sheetId,title),data(startRow,startColumn,rowData(values(formattedValue,userEnteredValue))))"

// SetRequest writes one cell.
type SetRequest struct {
	// Sheet names the sheet by title or gid. It may also be part of Cell.
	Sheet string
	// Cell is one cell in A1 notation: "B2" or "Texte!B2".
	Cell  string
	Value string
	// Expect, when set, is the value the cell must still show for the write
	// to go ahead. ExpectSet distinguishes "expect empty" from "no check".
	Expect    string
	ExpectSet bool
	// OverwriteFormula permits replacing a formula with a value.
	OverwriteFormula bool
	Input            string
	DryRun           bool
}

// cellRefPattern is a single A1 cell.
var cellRefPattern = regexp.MustCompile(`^([A-Za-z]{1,3})([1-9][0-9]{0,6})$`)

// SetCell writes one value into one cell.
func (c *Client) SetCell(ctx context.Context, id string, r SetRequest) (*SheetWriteResult, error) {
	if err := ValidateInput(r.Input); err != nil {
		return nil, err
	}
	sheetName, cell, named := splitA1(strings.TrimSpace(r.Cell))
	if !cellRefPattern.MatchString(cell) {
		return nil, errs.Newf(errs.CodeInvalidArgs, "not a single cell: %q", r.Cell).
			WithHint(`Name one cell in A1 notation, e.g. B2 or "Texte!B2". set writes exactly one cell.`)
	}
	cell = strings.ToUpper(cell)

	all, err := c.sheetList(ctx, id)
	if err != nil {
		return nil, err
	}
	want := strings.TrimSpace(r.Sheet)
	if named {
		if want != "" && !sameSheet(all, want, sheetName) {
			return nil, errs.Newf(errs.CodeInvalidArgs, "--sheet %q and the cell %q name different sheets", want, r.Cell).
				WithHint("Drop the sheet name from the cell, or drop --sheet.")
		}
		want = sheetName
	}
	sh, err := writeSheet(all, want)
	if err != nil {
		return nil, err
	}
	target := a1Range(sh.Title, cell)

	data, err := c.getSheet(ctx, id, sheetCellFields, true, target)
	if err != nil {
		return nil, err
	}
	current, formula := "", ""
	for _, s := range data.Sheets {
		if s == nil {
			continue
		}
		walkCells(s.Data, func(_, _ int64, cd *sheets.CellData) {
			current = cd.FormattedValue
			if cd.UserEnteredValue != nil && cd.UserEnteredValue.FormulaValue != nil {
				formula = *cd.UserEnteredValue.FormulaValue
			}
		})
	}

	result := &SheetWriteResult{
		SpreadsheetID: id,
		Range:         target,
		Occurrences:   1,
		Previous:      &current,
		URL:           SheetURL(id),
		APICalls:      2,
	}
	if r.ExpectSet && current != r.Expect {
		return nil, errs.Newf(errs.CodeInvalidArgs, "%s shows %q, not the expected %q", target, short(current), short(r.Expect)).
			WithHint("The cell changed since the edit was computed, or --expect is wrong. Read it again: text sheets read " + id + " --range \"" + target + "\" --output text.")
	}
	if formula != "" && !r.OverwriteFormula {
		return nil, errs.Newf(errs.CodeInvalidArgs, "%s holds a formula (%s)", target, short(formula)).
			WithHint("Writing a value would replace the formula. Pass --overwrite-formula if that is what you want.")
	}
	if r.DryRun {
		return result, nil
	}

	ctx, cancel := context.WithTimeout(ctx, c.opts.EffectiveTimeout())
	defer cancel()
	resp, err := c.sheets.Spreadsheets.Values.Update(id, target, &sheets.ValueRange{Values: [][]any{{r.Value}}}).
		ValueInputOption(valueInputOption(r.Input)).
		Context(ctx).
		Do()
	if err != nil {
		return nil, translate(err, c.acct, c.opts.Kind, true)
	}
	result.Applied = true
	result.APICalls = 3
	result.UpdatedCells = int(resp.UpdatedCells)
	if resp.UpdatedRange != "" {
		result.Range = resp.UpdatedRange
	}
	return result, nil
}

// SheetReplaceRequest is a literal find-and-replace over cell values.
type SheetReplaceRequest struct {
	Find    string
	Replace string
	// Sheet confines the replacement to one sheet; Range to an A1 range.
	// Without either it covers every visible sheet of cells.
	Sheet string
	Range string
	// MatchCase makes the search case-sensitive; EntireCell matches only
	// cells whose whole value is Find.
	MatchCase  bool
	EntireCell bool
	// All permits more than one match.
	All    bool
	DryRun bool
}

// ReplaceCells performs a literal find-and-replace in cell values.
//
// Formulas are not searched: a find for "Summe" must not rewrite
// =SUMME(A1:A9), and Sheets' own includeFormulas is left false. Hidden sheets
// are not searched unless named, for the reason they are not read.
func (c *Client) ReplaceCells(ctx context.Context, id string, r SheetReplaceRequest) (*SheetWriteResult, error) {
	if r.Find == "" {
		return nil, errs.New(errs.CodeInvalidArgs, "--find is empty").
			WithHint("Pass the exact text to replace. A lint finding's excerpt from a sheet is a row's text; take the cell's part of it.")
	}

	all, err := c.sheetList(ctx, id)
	if err != nil {
		return nil, err
	}
	// A bare range on a spreadsheet of several sheets is refused, not applied
	// to the first one: a read may assume the first sheet, a write may not.
	sheetName := strings.TrimSpace(r.Sheet)
	if _, _, named := splitA1(r.Range); r.Range != "" && !named && sheetName == "" {
		sh, err := writeSheet(all, "")
		if err != nil {
			return nil, err
		}
		sheetName = sh.Title
	}
	selected, err := selectSheets(all, ReadSheetOptions{Sheet: sheetName, Range: strings.TrimSpace(r.Range)})
	if err != nil {
		return nil, err
	}
	if len(selected) == 0 {
		return nil, errs.New(errs.CodeNotFound, "this spreadsheet has no visible sheet of cells to search").
			WithHint("Name a hidden sheet with --sheet to search it.")
	}
	var ranges []string
	var reqs []*sheets.Request
	for _, i := range selected {
		sh := all[i]
		ranges = append(ranges, a1Range(sh.Title, r.Range))
		fr := &sheets.FindReplaceRequest{
			Find:            r.Find,
			Replacement:     r.Replace,
			MatchCase:       r.MatchCase,
			MatchEntireCell: r.EntireCell,
		}
		if r.Range != "" {
			_, cells, _ := splitA1(r.Range)
			gr, err := parseGridRange(cells)
			if err != nil {
				return nil, err
			}
			gr.SheetId = sh.SheetID
			gr.ForceSendFields = append(gr.ForceSendFields, "SheetId")
			fr.Range = gr
		} else {
			fr.SheetId = sh.SheetID
			// Sheet id 0 is the first sheet, and omitempty would drop it —
			// and a request with no scope at all is rejected by the API.
			fr.ForceSendFields = []string{"SheetId"}
		}
		reqs = append(reqs, &sheets.Request{FindReplace: fr})
	}

	data, err := c.getSheet(ctx, id, sheetCellFields, true, ranges...)
	if err != nil {
		return nil, err
	}
	titles := map[int64]string{}
	for _, s := range all {
		titles[s.SheetID] = s.Title
	}
	count := 0
	var cells []string
	for _, s := range data.Sheets {
		if s == nil || s.Properties == nil {
			continue
		}
		title := titles[s.Properties.SheetId]
		walkCells(s.Data, func(row, col int64, cd *sheets.CellData) {
			if cd.UserEnteredValue != nil && cd.UserEnteredValue.FormulaValue != nil {
				return
			}
			n := countCellMatches(cd.FormattedValue, r.Find, r.MatchCase, r.EntireCell)
			if n > 0 {
				count += n
				cells = append(cells, quoteSheet(title)+"!"+cellName(row, col))
			}
		})
	}

	result := &SheetWriteResult{
		SpreadsheetID: id,
		Range:         strings.Join(ranges, ","),
		Occurrences:   count,
		Cells:         cells,
		URL:           SheetURL(id),
		APICalls:      2,
	}
	if count == 0 {
		return nil, errs.Newf(errs.CodeNotFound, "no match for %q in the cells searched", short(r.Find)).
			WithHint("The text must match a cell's value as the sheet shows it; formulas are not searched. Read it first: text sheets read " + id + " --output text.")
	}
	if count > 1 && !r.All {
		return nil, errs.Newf(errs.CodeInvalidArgs, "%q matches %d times, in %s", short(r.Find), count, listCells(cells)).
			WithHint("Pass --all to replace every occurrence, narrow it with --sheet or --range, or use text sheets set on the one cell you mean.")
	}
	if r.DryRun {
		return result, nil
	}

	ctx, cancel := context.WithTimeout(ctx, c.opts.EffectiveTimeout())
	defer cancel()
	resp, err := c.sheets.Spreadsheets.BatchUpdate(id, &sheets.BatchUpdateSpreadsheetRequest{Requests: reqs}).
		Context(ctx).
		Do()
	if err != nil {
		return nil, translate(err, c.acct, c.opts.Kind, true)
	}
	result.Applied = true
	result.APICalls = 3
	changed, values := 0, 0
	for _, rep := range resp.Replies {
		if rep != nil && rep.FindReplace != nil {
			changed += int(rep.FindReplace.OccurrencesChanged)
			values += int(rep.FindReplace.ValuesChanged)
		}
	}
	result.UpdatedCells = values
	if changed != count {
		// The API's count is what happened; the local one is what was
		// checked. A difference is the race this API cannot refuse, so it is
		// reported rather than smoothed over.
		result.Warning = "the sheet reported " + strconv.Itoa(changed) + " replacement(s) where the read found " +
			strconv.Itoa(count) + "; it may have changed between the read and the write — check it"
		result.Occurrences = changed
	}
	return result, nil
}

// AppendRequest adds one row after the data of a sheet.
type AppendRequest struct {
	Sheet  string
	Values []string
	Input  string
	DryRun bool
}

// AppendRow adds a row below the last row of the sheet's table. It is the
// spreadsheet's `docs insert`: new content, nothing existing rewritten.
func (c *Client) AppendRow(ctx context.Context, id string, r AppendRequest) (*SheetWriteResult, error) {
	if err := ValidateInput(r.Input); err != nil {
		return nil, err
	}
	empty := true
	for _, v := range r.Values {
		if strings.TrimSpace(v) != "" {
			empty = false
		}
	}
	if empty {
		return nil, errs.New(errs.CodeInvalidArgs, "nothing to append").
			WithHint(`Pass the row's cells as arguments: text sheets append <sheet> --sheet Texte "Headline" "Beschreibung".`)
	}

	all, err := c.sheetList(ctx, id)
	if err != nil {
		return nil, err
	}
	sh, err := writeSheet(all, strings.TrimSpace(r.Sheet))
	if err != nil {
		return nil, err
	}
	target := a1Range(sh.Title, "")
	result := &SheetWriteResult{
		SpreadsheetID: id,
		Range:         target,
		Occurrences:   1,
		URL:           SheetURL(id),
		APICalls:      1,
	}
	if r.DryRun {
		return result, nil
	}

	row := make([]any, 0, len(r.Values))
	for _, v := range r.Values {
		row = append(row, v)
	}
	ctx, cancel := context.WithTimeout(ctx, c.opts.EffectiveTimeout())
	defer cancel()
	resp, err := c.sheets.Spreadsheets.Values.Append(id, target, &sheets.ValueRange{Values: [][]any{row}}).
		ValueInputOption(valueInputOption(r.Input)).
		// INSERT_ROWS pushes whatever sits below the table down instead of
		// writing over it: an append must not overwrite anything.
		InsertDataOption("INSERT_ROWS").
		Context(ctx).
		Do()
	if err != nil {
		return nil, translate(err, c.acct, c.opts.Kind, true)
	}
	result.Applied = true
	result.APICalls = 2
	if u := resp.Updates; u != nil {
		result.UpdatedCells = int(u.UpdatedCells)
		if u.UpdatedRange != "" {
			result.Range = u.UpdatedRange
		}
	}
	return result, nil
}

// sheetList reads the sheet list, the first call of every write.
func (c *Client) sheetList(ctx context.Context, id string) ([]Sheet, error) {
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
	return all, nil
}

// writeSheet picks the sheet a single-target write goes to.
//
// A spreadsheet with several sheets of cells and no sheet named is an error,
// not a guess, for the reason a multi-tab document is: writing to the first
// sheet because it is first quietly edits the wrong table.
func writeSheet(all []Sheet, want string) (Sheet, error) {
	if want != "" {
		idx, err := selectSheets(all, ReadSheetOptions{Sheet: want})
		if err != nil {
			return Sheet{}, err
		}
		return all[idx[0]], nil
	}
	// Hidden sheets are not candidates for an unnamed target: the user who
	// sees one sheet means that one. Naming a hidden sheet still reaches it.
	var grid []Sheet
	for _, s := range all {
		if s.Type != "OBJECT" && !s.Hidden {
			grid = append(grid, s)
		}
	}
	switch len(grid) {
	case 0:
		return Sheet{}, errs.New(errs.CodeNotFound, "this spreadsheet has no visible sheet of cells").
			WithHint("Name a hidden sheet with --sheet to write to it.")
	case 1:
		return grid[0], nil
	}
	names := make([]string, 0, len(grid))
	for _, s := range grid {
		names = append(names, s.Title+" ("+strconv.FormatInt(s.SheetID, 10)+")")
	}
	return Sheet{}, errs.Newf(errs.CodeInvalidArgs, "the spreadsheet has %d sheets; name the one to write to", len(grid)).
		WithHint("Pass --sheet <title|gid>, or put the sheet in the cell (\"Texte!B2\"). Sheets: " + strings.Join(names, ", ") + ".")
}

// walkCells calls fn for every cell that is present in the grid data, with its
// absolute zero-based row and column.
func walkCells(grids []*sheets.GridData, fn func(row, col int64, cd *sheets.CellData)) {
	for _, g := range grids {
		if g == nil {
			continue
		}
		for ri, rd := range g.RowData {
			if rd == nil {
				continue
			}
			for ci, cd := range rd.Values {
				if cd == nil {
					continue
				}
				fn(g.StartRow+int64(ri), g.StartColumn+int64(ci), cd)
			}
		}
	}
}

// countCellMatches counts non-overlapping matches in one cell value, the way
// Sheets' find-and-replace does.
func countCellMatches(value, find string, matchCase, entire bool) int {
	if value == "" || find == "" {
		return 0
	}
	if !matchCase {
		value, find = strings.ToLower(value), strings.ToLower(find)
	}
	if entire {
		if value == find {
			return 1
		}
		return 0
	}
	return strings.Count(value, find)
}

// cellName is the A1 name of a zero-based row and column: (0, 0) is A1.
func cellName(row, col int64) string {
	return columnName(col) + strconv.FormatInt(row+1, 10)
}

// columnName turns a zero-based column index into letters: 0 is A, 26 is AA.
func columnName(col int64) string {
	var b []byte
	for n := col + 1; n > 0; n = (n - 1) / 26 {
		b = append([]byte{byte('A' + (n-1)%26)}, b...)
	}
	return string(b)
}

// columnIndex turns column letters into a zero-based index.
func columnIndex(letters string) int64 {
	var n int64
	for _, r := range strings.ToUpper(letters) {
		n = n*26 + int64(r-'A'+1)
	}
	return n - 1
}

// a1Part is one end of an A1 range: a column, a row, or both. -1 is absent.
var a1PartPattern = regexp.MustCompile(`^([A-Za-z]{0,3})([0-9]{0,7})$`)

func parseA1Part(s string) (col, row int64, ok bool) {
	m := a1PartPattern.FindStringSubmatch(s)
	if m == nil || (m[1] == "" && m[2] == "") {
		return 0, 0, false
	}
	col, row = -1, -1
	if m[1] != "" {
		col = columnIndex(m[1])
	}
	if m[2] != "" {
		n, err := strconv.ParseInt(m[2], 10, 64)
		if err != nil || n < 1 {
			return 0, 0, false
		}
		row = n - 1
	}
	return col, row, true
}

// parseGridRange converts the cell part of an A1 range — B2, B2:D40, A:C, 2:5,
// B2:B — into the zero-based, end-exclusive GridRange the batch API takes. An
// absent end leaves that side unbounded, as A1 notation does.
func parseGridRange(cells string) (*sheets.GridRange, error) {
	bad := errs.Newf(errs.CodeInvalidArgs, "not an A1 range: %q", cells).
		WithHint(`Use A1 notation: "B2:D40", "A:C", "2:5" or "Texte!B2:B".`)
	start, end, isRange := strings.Cut(cells, ":")
	if !isRange {
		end = start
	}
	sc, sr, ok := parseA1Part(start)
	if !ok {
		return nil, bad
	}
	ec, er, ok := parseA1Part(end)
	if !ok {
		return nil, bad
	}
	gr := &sheets.GridRange{}
	if sc >= 0 {
		gr.StartColumnIndex = sc
	}
	if sr >= 0 {
		gr.StartRowIndex = sr
	}
	if ec >= 0 {
		gr.EndColumnIndex = ec + 1
	}
	if er >= 0 {
		gr.EndRowIndex = er + 1
	}
	if (ec >= 0 && ec < sc) || (er >= 0 && er < sr) {
		return nil, bad
	}
	return gr, nil
}

// quoteSheet quotes a sheet title for an A1 reference.
func quoteSheet(title string) string {
	return "'" + strings.ReplaceAll(title, "'", "''") + "'"
}

// listCells names the matched cells in an error, up to a readable number.
func listCells(cells []string) string {
	const max = 8
	if len(cells) <= max {
		return strings.Join(cells, ", ")
	}
	return strings.Join(cells[:max], ", ") + " and " + strconv.Itoa(len(cells)-max) + " more"
}
