package cmd

import (
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/KLIXPERT-io/text-cli/internal/errs"
	"github.com/KLIXPERT-io/text-cli/internal/gdocs"
	"github.com/KLIXPERT-io/text-cli/internal/output"
	"github.com/spf13/cobra"
)

// sheetsProvider is the name reported in meta.provider, matching the fetcher's
// registry name so `text sheets read` and `text lint --url <sheet>` name the
// same backend.
const sheetsProvider = "gsheets"

func newSheetsCmd() *cobra.Command {
	var (
		serviceAccount string
		timeout        time.Duration
	)

	c := &cobra.Command{
		Use:     "sheets",
		Aliases: []string{"gsheets", "sheet"},
		Short:   "Read, edit, and review Google Sheets",
		Long: `sheets works with Google Sheets: read one as markdown tables, change cells,
append rows, read the comments on it, and reply to them.

The write commands are narrow on purpose. ` + "`sheets set`" + ` writes one cell and,
with --expect, only if it still holds the value the edit was based on;
` + "`sheets replace`" + ` changes a literal string and refuses an ambiguous match;
` + "`sheets append`" + ` adds a row. None of them touches a formula unless told to.
Unlike Docs, the Sheets API cannot reject a write because the sheet changed
since it was read, so these checks narrow that window rather than close it.

Copy often lives in a spreadsheet — a content plan, ad texts, product
descriptions one per row — and every analysis command reads one directly,
because a Google Sheets URL routes to this backend automatically:

  text lint --url https://docs.google.com/spreadsheets/d/<id>/edit
  text readability --url https://docs.google.com/spreadsheets/d/<id>/edit
  text compliance --url https://docs.google.com/spreadsheets/d/<id>/edit

Each row of a sheet is one table row, and the strip pass reads a table row as
a sentence, so a sheet of one headline per row is scored headline by headline.

It uses the same service account as text docs, and the same rule applies:
the spreadsheet has to be shared with the account's address, and the Google
Sheets API has to be enabled on the key's project.

  text sheets whoami      # prints the address to share the spreadsheet with`,
	}

	read := &cobra.Command{
		Use:   "read <sheet>",
		Short: "Read a spreadsheet as markdown tables",
		Long: `read fetches a spreadsheet and prints its cells as markdown: one pipe table
per sheet, first row as the header, with the sheet's title as a heading when
more than one sheet is printed.

A cell is printed the way the sheet shows it — the formatted number, the
date in the sheet's locale, the result of a formula rather than the formula.
Empty rows and the empty columns around the data are left out.

Every visible sheet is read by default. Hidden sheets (usually lookup tables
and helper formulas) are skipped unless --include-hidden is passed or one is
named with --sheet; chart-only sheets have no cells and are never read. The
sheets field lists every sheet with its gid, read or not.

The #gid in a pasted URL is ignored: the browser writes whichever tab was
open. Pick a sheet with --sheet <title|gid>, and cells with --range in A1
notation.

Examples:
  text sheets read https://docs.google.com/spreadsheets/d/<id>/edit
  text sheets read <id> --sheet "Q3 Plan" --output text
  text sheets read <id> --range "Texte!B2:B200" --output text | text lint
  text sheets read <id> --include-hidden --output table`,
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			s := getState(cmd)
			id, err := sheetsID(args)
			if err != nil {
				return err
			}
			sheet, _ := cmd.Flags().GetString("sheet")
			rng, _ := cmd.Flags().GetString("range")
			includeHidden, _ := cmd.Flags().GetBool("include-hidden")

			client, err := s.openDocs(cmd.Context(), serviceAccount, timeout, gdocs.Options{Kind: gdocs.KindSpreadsheet})
			if err != nil {
				return err
			}
			sp, err := client.ReadSheet(cmd.Context(), id, gdocs.ReadSheetOptions{
				Sheet:         sheet,
				Range:         strings.TrimSpace(rng),
				IncludeHidden: includeHidden,
			})
			if err != nil {
				return err
			}

			// The sheet list is one call; the cells a second, made only when a
			// sheet was selected.
			calls := 1
			rows := []output.Row{}
			for _, sh := range sp.Sheets {
				if sh.Read {
					calls = 2
				}
				rows = append(rows, output.Row{
					"sheet_id": sh.SheetID,
					"title":    sh.Title,
					"type":     sh.Type,
					"hidden":   sh.Hidden,
					"read":     sh.Read,
					"rows":     sh.Rows,
					"columns":  sh.Columns,
				})
			}

			return emitResult(cmd, emitOpts{
				Data:    sp,
				Meta:    sheetsMeta(1, calls),
				Columns: []string{"sheet_id", "title", "type", "hidden", "read", "rows", "columns"},
				Rows:    rows,
				Records: []any{sp},
				Text: func(w io.Writer) error {
					_, err := fmt.Fprintln(w, sp.Content)
					return err
				},
			})
		},
	}
	read.Flags().String("sheet", "", "read one sheet, by title or gid (default: every visible sheet)")
	read.Flags().String("range", "", `A1 range to read, e.g. "B2:D40" or "Texte!A:C"`)
	read.Flags().Bool("include-hidden", false, "read hidden sheets too")

	comments := &cobra.Command{
		Use:     "comments <sheet>",
		Aliases: []string{"comment-list"},
		Short:   "List the comment threads on a spreadsheet",
		Long: `comments lists the review threads on a spreadsheet, newest reply last.

Comments on a spreadsheet live in Google Drive, exactly as they do for a
document; ` + "`quoted`" + ` is the value of the cell a comment was made on, when
Google reports one.

Resolved threads are left out unless you ask for them.

Examples:
  text sheets comments <id>
  text sheets comments <id> --include-resolved --output table
  text sheets reply <id> <comment-id> "Gekürzt auf 90 Zeichen." --resolve`,
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			s := getState(cmd)
			id, err := sheetsID(args)
			if err != nil {
				return err
			}
			includeResolved, _ := cmd.Flags().GetBool("include-resolved")
			limit, _ := cmd.Flags().GetInt("limit")

			client, err := s.openDocs(cmd.Context(), serviceAccount, timeout, gdocs.Options{Kind: gdocs.KindSpreadsheet, Comments: true})
			if err != nil {
				return err
			}
			threads, err := client.Comments(cmd.Context(), id, gdocs.CommentOptions{
				IncludeResolved: includeResolved,
				Limit:           limit,
			})
			if err != nil {
				return err
			}

			return emitResult(cmd, emitOpts{
				Data:    map[string]any{"spreadsheet_id": id, "url": gdocs.SheetURL(id), "comments": threads},
				Meta:    sheetsMeta(len(threads), 1),
				Columns: []string{"id", "author", "resolved", "replies", "quoted", "content"},
				Rows:    commentRows(threads),
				Records: commentRecords(threads),
				Text:    func(w io.Writer) error { return writeCommentsText(w, threads) },
			})
		},
	}
	comments.Flags().Bool("include-resolved", false, "include threads that have been resolved")
	comments.Flags().Int("limit", 0, "maximum number of threads to return")

	reply := &cobra.Command{
		Use:   "reply <sheet> <comment-id> [text]",
		Short: "Reply to a comment thread, optionally resolving it",
		Long: `reply posts into an existing thread on a spreadsheet. --resolve closes the
thread with the same call.

Comment ids come from ` + "`text sheets comments <sheet>`" + `.

Examples:
  text sheets reply <id> AAABBBCCC "Neu formuliert."
  text sheets reply <id> AAABBBCCC "erledigt" --resolve
  text sheets reply <id> AAABBBCCC --reopen --text "Ist wieder drin."`,
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			s := getState(cmd)
			id, rest, err := sheetsIDAndRest(args)
			if err != nil {
				return err
			}
			if len(rest) == 0 {
				return errs.New(errs.CodeInvalidArgs, "no comment id").
					WithHint("List the threads first: text sheets comments <sheet>.")
			}
			commentID, rest := rest[0], rest[1:]

			flagText, _ := cmd.Flags().GetString("text")
			resolve, _ := cmd.Flags().GetBool("resolve")
			reopen, _ := cmd.Flags().GetBool("reopen")
			action, err := replyAction(resolve, reopen)
			if err != nil {
				return err
			}

			body := strings.Join(rest, " ")
			if flagText != "" {
				if body, err = s.docsBody(rest, flagText); err != nil {
					return err
				}
			}

			client, err := s.openDocs(cmd.Context(), serviceAccount, timeout, gdocs.Options{Kind: gdocs.KindSpreadsheet, Write: true, Comments: true})
			if err != nil {
				return err
			}
			posted, err := client.Reply(cmd.Context(), id, commentID, gdocs.ReplyOptions{Content: body, Action: action})
			if err != nil {
				return err
			}
			return emitReply(cmd, posted, commentID, sheetsMeta(1, 1))
		},
	}
	reply.Flags().String("text", "", `the reply text ("-" reads stdin)`)
	reply.Flags().Bool("resolve", false, "resolve the thread with this reply")
	reply.Flags().Bool("reopen", false, "reopen a resolved thread")

	set := &cobra.Command{
		Use:   "set <sheet> <cell> [value]",
		Short: "Write one value into one cell",
		Long: `set writes one value into one cell, named in A1 notation ("B2", or
"Texte!B2" to name the sheet in the cell).

The cell is read first and its previous value is in the result. Three guards:

  * --expect "<old value>" refuses the write unless the cell still shows that
    value. Use it whenever the new value was computed from the old one — a
    rewrite of a headline, say. The Sheets API cannot pin a write to the
    version that was read (Docs can), so this check is the protection against
    overwriting someone else's edit; a narrow gap of one request remains.
  * A cell that holds a formula is not overwritten unless --overwrite-formula
    is passed.
  * On a spreadsheet with several sheets, the sheet must be named: --sheet,
    or in the cell.

The value is stored as given (--input raw): text that starts with "=" stays
text. --input user parses it as if typed into Sheets, so numbers, dates and
formulas become what they look like. --clear empties the cell.

Examples:
  text sheets set <id> "Texte!B2" "Termine ab Montag." --expect "Termine diese Woche."
  text sheets set <id> B2 --sheet Texte --text - < neu.txt
  text sheets set <id> "Texte!C2" "=LEN(A2)" --input user --overwrite-formula
  text sheets set <id> "Texte!B9" --clear --dry-run`,
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			s := getState(cmd)
			id, rest, err := sheetsIDAndRest(args)
			if err != nil {
				return err
			}
			if len(rest) == 0 {
				return errs.New(errs.CodeInvalidArgs, "no cell given").
					WithHint(`Name one cell: text sheets set <sheet> "Texte!B2" "new value".`)
			}
			cell, rest := rest[0], rest[1:]
			sheet, _ := cmd.Flags().GetString("sheet")
			flagText, _ := cmd.Flags().GetString("text")
			expect, _ := cmd.Flags().GetString("expect")
			overwrite, _ := cmd.Flags().GetBool("overwrite-formula")
			inputMode, _ := cmd.Flags().GetString("input")
			clear, _ := cmd.Flags().GetBool("clear")
			dryRun, _ := cmd.Flags().GetBool("dry-run")
			if err := gdocs.ValidateInput(inputMode); err != nil {
				return err
			}

			value := ""
			if clear {
				if len(rest) > 0 || flagText != "" {
					return errs.New(errs.CodeInvalidArgs, "--clear and a value contradict each other").
						WithHint("Pass a value, or --clear to empty the cell.")
				}
			} else if value, err = s.docsBody(rest, flagText); err != nil {
				return err
			}

			client, err := s.openDocs(cmd.Context(), serviceAccount, timeout, gdocs.Options{Kind: gdocs.KindSpreadsheet, Write: true})
			if err != nil {
				return err
			}
			result, err := client.SetCell(cmd.Context(), id, gdocs.SetRequest{
				Sheet:            sheet,
				Cell:             cell,
				Value:            value,
				Expect:           expect,
				ExpectSet:        cmd.Flags().Changed("expect"),
				OverwriteFormula: overwrite,
				Input:            inputMode,
				DryRun:           dryRun,
			})
			if err != nil {
				return err
			}
			return emitSheetWrite(cmd, result, func(w io.Writer) error {
				prev := ""
				if result.Previous != nil {
					prev = *result.Previous
				}
				verb := "set"
				if !result.Applied {
					verb = "dry run: would set"
				}
				_, err := fmt.Fprintf(w, "%s %s (was %q)\n", verb, result.Range, prev)
				return err
			})
		},
	}
	set.Flags().String("sheet", "", "the sheet, by title or gid (required when there are several and the cell names none)")
	set.Flags().String("text", "", `the value ("-" reads stdin)`)
	set.Flags().String("expect", "", "refuse unless the cell currently shows exactly this")
	set.Flags().Bool("overwrite-formula", false, "permit replacing a formula with a value")
	set.Flags().String("input", gdocs.InputRaw, "how the value is stored: raw (as given) | user (parsed like the Sheets UI)")
	set.Flags().Bool("clear", false, "empty the cell")
	set.Flags().Bool("dry-run", false, "read and validate without writing")

	replace := &cobra.Command{
		Use:   "replace <sheet>",
		Short: "Replace one exact string in cell values",
		Long: `replace changes a literal string in the cells of a spreadsheet — the
spreadsheet twin of text docs replace.

The cells are read and the matches counted first, and the result names every
matched cell in A1 notation:

  * A --find that matches more than once is refused unless --all is passed,
    and the error lists the cells.
  * A --find that matches nothing is not_found, never a silent no-op.
  * Formulas are never searched or rewritten, only values.
  * Hidden sheets are not touched unless named with --sheet.

The match is literal and case-insensitive by default; --match-case and
--entire-cell narrow it. Every visible sheet is searched unless --sheet or
--range narrows it; a --range without a sheet name needs --sheet when the
spreadsheet has several.

The Sheets API cannot pin a write to the version that was read, so the count
is checked again in the API's answer: if the two differ, the sheet changed in
between and the result carries a warning saying so.

Examples:
  text sheets replace <id> --find "Die Inanspruchnahme" --replace "Die Nutzung" --dry-run
  text sheets replace <id> --find "Augenlasern" --replace "Lasik" --sheet Texte --all
  text sheets replace <id> --find "2025" --replace "2026" --range "Texte!D2:D" --all`,
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			s := getState(cmd)
			id, err := sheetsID(args)
			if err != nil {
				return err
			}
			find, _ := cmd.Flags().GetString("find")
			replaceWith, _ := cmd.Flags().GetString("replace")
			sheet, _ := cmd.Flags().GetString("sheet")
			rng, _ := cmd.Flags().GetString("range")
			all, _ := cmd.Flags().GetBool("all")
			matchCase, _ := cmd.Flags().GetBool("match-case")
			entire, _ := cmd.Flags().GetBool("entire-cell")
			dryRun, _ := cmd.Flags().GetBool("dry-run")

			if !cmd.Flags().Changed("replace") {
				return errs.New(errs.CodeInvalidArgs, "--replace is required").
					WithHint(`Pass --replace "" to delete the matched text.`)
			}

			client, err := s.openDocs(cmd.Context(), serviceAccount, timeout, gdocs.Options{Kind: gdocs.KindSpreadsheet, Write: true})
			if err != nil {
				return err
			}
			result, err := client.ReplaceCells(cmd.Context(), id, gdocs.SheetReplaceRequest{
				Find:       find,
				Replace:    replaceWith,
				Sheet:      sheet,
				Range:      strings.TrimSpace(rng),
				MatchCase:  matchCase,
				EntireCell: entire,
				All:        all,
				DryRun:     dryRun,
			})
			if err != nil {
				return err
			}
			return emitSheetWrite(cmd, result, func(w io.Writer) error {
				if !result.Applied {
					_, err := fmt.Fprintf(w, "dry run: %d occurrence(s) would be replaced in %s\n", result.Occurrences, strings.Join(result.Cells, ", "))
					return err
				}
				if _, err := fmt.Fprintf(w, "replaced %d occurrence(s) in %s\n", result.Occurrences, strings.Join(result.Cells, ", ")); err != nil {
					return err
				}
				if result.Warning != "" {
					_, err := fmt.Fprintf(w, "warning: %s\n", result.Warning)
					return err
				}
				return nil
			})
		},
	}
	replace.Flags().String("find", "", "the exact text to replace")
	replace.Flags().String("replace", "", "what to put in its place")
	replace.Flags().String("sheet", "", "confine the replacement to one sheet, by title or gid")
	replace.Flags().String("range", "", `confine it to an A1 range, e.g. "Texte!B2:B200"`)
	replace.Flags().Bool("all", false, "replace every occurrence instead of refusing an ambiguous match")
	replace.Flags().Bool("match-case", false, "make the match case-sensitive")
	replace.Flags().Bool("entire-cell", false, "match only cells whose whole value is --find")
	replace.Flags().Bool("dry-run", false, "count the matches without writing")

	appendRow := &cobra.Command{
		Use:   "append <sheet> <cell>...",
		Short: "Add one row after a sheet's table",
		Long: `append adds one row below the last row of a sheet's table — the spreadsheet
twin of text docs insert. Each argument is one cell, left to right. Rows
below the table are pushed down, never written over.

Values are stored as given (--input raw); --input user parses them like the
Sheets UI. On a spreadsheet with several sheets, --sheet is required.

Examples:
  text sheets append <id> --sheet Texte "Grauer Star" "Kurz erklärt in drei Minuten."
  text sheets append <id> --sheet Log "2026-12-14" "Amstad 31 → 58" --input user`,
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			s := getState(cmd)
			id, rest, err := sheetsIDAndRest(args)
			if err != nil {
				return err
			}
			sheet, _ := cmd.Flags().GetString("sheet")
			inputMode, _ := cmd.Flags().GetString("input")
			dryRun, _ := cmd.Flags().GetBool("dry-run")
			if err := gdocs.ValidateInput(inputMode); err != nil {
				return err
			}

			client, err := s.openDocs(cmd.Context(), serviceAccount, timeout, gdocs.Options{Kind: gdocs.KindSpreadsheet, Write: true})
			if err != nil {
				return err
			}
			result, err := client.AppendRow(cmd.Context(), id, gdocs.AppendRequest{
				Sheet:  sheet,
				Values: rest,
				Input:  inputMode,
				DryRun: dryRun,
			})
			if err != nil {
				return err
			}
			return emitSheetWrite(cmd, result, func(w io.Writer) error {
				if !result.Applied {
					_, err := fmt.Fprintf(w, "dry run: %d cell(s) would be appended to %s\n", len(rest), result.Range)
					return err
				}
				_, err := fmt.Fprintf(w, "appended %s\n", result.Range)
				return err
			})
		},
	}
	appendRow.Flags().String("sheet", "", "the sheet, by title or gid (required when there are several)")
	appendRow.Flags().String("input", gdocs.InputRaw, "how values are stored: raw (as given) | user (parsed like the Sheets UI)")
	appendRow.Flags().Bool("dry-run", false, "validate without writing")

	whoami := &cobra.Command{
		Use:   "whoami",
		Short: "Print the address to share spreadsheets with",
		Long: `whoami prints the service account this CLI authenticates as — the address a
spreadsheet has to be shared with. It is the same account text docs uses.

Examples:
  text sheets whoami
  text sheets whoami --output text`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			s := getState(cmd)
			client, err := s.openDocs(cmd.Context(), serviceAccount, timeout, gdocs.Options{Kind: gdocs.KindSpreadsheet})
			if err != nil {
				return err
			}
			return emitWhoami(cmd, client.Account(), sheetsMeta(0, 0))
		},
	}

	pf := c.PersistentFlags()
	pf.StringVar(&serviceAccount, "service-account", "", "path to a Google service account key (overrides config and env)")
	pf.DurationVar(&timeout, "timeout", gdocs.DefaultTimeout, "per-request timeout")

	c.AddCommand(read, comments, reply, set, replace, appendRow, whoami)
	return c
}

// sheetsID resolves the single spreadsheet argument.
func sheetsID(args []string) (string, error) {
	if len(args) == 0 {
		return "", errs.New(errs.CodeInvalidArgs, "no spreadsheet given").
			WithHint("Pass a spreadsheet URL or id: text sheets read https://docs.google.com/spreadsheets/d/<id>/edit.")
	}
	if len(args) > 1 {
		return "", errs.Newf(errs.CodeInvalidArgs, "expected one spreadsheet, got %d arguments", len(args)).
			WithHint("Each sheets command works on one spreadsheet. Analysing several at once is what --url is for: text lint --url <a> --url <b>.")
	}
	return gdocs.ParseSheetID(args[0])
}

// sheetsIDAndRest splits the spreadsheet argument off the front.
func sheetsIDAndRest(args []string) (string, []string, error) {
	if len(args) == 0 {
		return "", nil, errs.New(errs.CodeInvalidArgs, "no spreadsheet given").
			WithHint("Pass a spreadsheet URL or id first: text sheets <command> https://docs.google.com/spreadsheets/d/<id>/edit ….")
	}
	id, err := gdocs.ParseSheetID(args[0])
	if err != nil {
		return "", nil, err
	}
	return id, args[1:], nil
}

// emitSheetWrite renders what a spreadsheet mutation did, in every format.
func emitSheetWrite(cmd *cobra.Command, r *gdocs.SheetWriteResult, text func(io.Writer) error) error {
	prev := ""
	if r.Previous != nil {
		prev = *r.Previous
	}
	return emitResult(cmd, emitOpts{
		Data:    r,
		Meta:    sheetsMeta(1, r.APICalls),
		Columns: []string{"spreadsheet_id", "applied", "range", "occurrences", "cells", "previous", "warning"},
		Rows: []output.Row{{
			"spreadsheet_id": r.SpreadsheetID,
			"applied":        r.Applied,
			"range":          r.Range,
			"occurrences":    r.Occurrences,
			"cells":          oneLine(strings.Join(r.Cells, " "), docsCellWidth),
			"previous":       oneLine(prev, docsCellWidth),
			"warning":        r.Warning,
		}},
		Records: []any{r},
		Text:    text,
	})
}

// sheetsMeta is the envelope metadata for a sheets call. Nothing is cached, for
// the reason docsMeta gives.
func sheetsMeta(files, apiCalls int) output.Meta {
	return output.Meta{
		Provider:  sheetsProvider,
		Documents: files,
		APICalls:  apiCalls,
	}
}
