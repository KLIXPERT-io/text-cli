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
		Short:   "Read Google Sheets and work with their comments",
		Long: `sheets works with Google Sheets: read one as markdown tables, read the
comments on it, and reply to them.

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
			if len(args) == 0 {
				return errs.New(errs.CodeInvalidArgs, "no spreadsheet given").
					WithHint("Pass a spreadsheet URL or id: text sheets reply <sheet> <comment-id> \"done\".")
			}
			id, err := gdocs.ParseSheetID(args[0])
			if err != nil {
				return err
			}
			rest := args[1:]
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

	c.AddCommand(read, comments, reply, whoami)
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

// sheetsMeta is the envelope metadata for a sheets call. Nothing is cached, for
// the reason docsMeta gives.
func sheetsMeta(files, apiCalls int) output.Meta {
	return output.Meta{
		Provider:  sheetsProvider,
		Documents: files,
		APICalls:  apiCalls,
	}
}
