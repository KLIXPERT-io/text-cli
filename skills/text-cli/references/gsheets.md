# Google Sheets — `text sheets`

```bash
text sheets whoami                     # the address a spreadsheet must be shared with
text sheets read <sheet>               # every visible sheet, as markdown tables
text sheets set <sheet> <cell> [value] # write one cell; --expect "<old>" guards it
text sheets replace <sheet> --find X --replace Y
text sheets append <sheet> <cell>...   # add one row after the table
text sheets comments <sheet>           # open review threads
text sheets reply <sheet> <id> [text]  # reply, optionally --resolve
```

`<sheet>` is a spreadsheet URL or the bare id. A Google Docs URL is pointed at `text docs`; Slides and Forms are rejected by name.

**Free** (no per-call billing) but **credentialed**: the same service account as `text docs`, the Google Sheets API enabled on its project, and the spreadsheet shared with the account. **Nothing here is cached.**

**`set`, `replace`, `append` and `reply` write.** Treat them like a commit: act on a specific instruction, `--dry-run` first when you did not read the target yourself.

---

## Access

Exactly as for documents (see [gdocs.md](gdocs.md)): `text sheets whoami` prints the address, and **`not_found` (exit 4) means "not shared yet"**, not a wrong id. Tell the user to share the spreadsheet with that address as Viewer, and stop. Exit 2 names a missing key or a disabled API (Sheets or Drive); the hint links the console page.

---

## `--url` is the same spreadsheet, in every other command

A Google Sheets URL routes to the `gsheets` backend automatically:

```bash
text lint --url <sheet-url>              # every visible sheet
text compliance --url <sheet-url>        # ad texts in a sheet, checked row by row
text readability --url <sheet-url> --lang de
```

`--url` reads **every visible sheet**. To analyse one sheet or one column, read it and pipe it:

```bash
text sheets read <sheet> --sheet "Texte" --range B2:B200 --output text | text lint
```

---

## How cells become text

- One markdown pipe table per sheet, first row as the header. With more than one sheet, each gets its title as a `#` heading; a single sheet gets none.
- A cell is its **formatted value**: what the sheet shows, so a formula's result, a number with its currency, a date in the sheet's locale.
- Empty rows and the empty columns around the data are dropped. Line breaks in a cell become spaces and `|` is escaped, so a row stays one line.
- **The strip pass reads each row as one sentence** (cells joined by commas). A sheet of headlines is scored headline by headline, and a lint excerpt is a row's text, not a cell address. Find the cell yourself in `sheets read` output if the user needs it.

## Selecting

| flag | meaning |
|---|---|
| `--sheet <title\|gid>` | one sheet. Exact title, then case-insensitive, or the numeric gid. Reads a hidden sheet too. |
| `--range <A1>` | `B2:D40` (on `--sheet`, or the first sheet) or `'Q3 Plan'!A:C` (selects that sheet). Contradicting `--sheet` is `invalid_args`. |
| `--include-hidden` | read hidden sheets in a full read; they are skipped by default (lookup tables, helper formulas). |

The `#gid=` in a pasted URL is **ignored**: it is whichever tab was open when the URL was copied. Use `--sheet` to pick one. `data.sheets` lists every sheet with `sheet_id` (the gid), `title`, `type`, `hidden`, `read`, `rows` and `columns`, so the values `--sheet` accepts are in every `read` result. Chart-only (`OBJECT`) sheets have no cells and are never read.

A sheet **published to the web** (`/spreadsheets/d/e/…/pubhtml`) has no file id. It is a public page, so `--url` sends it to the web scraper (billed), and `text sheets` refuses it.

---

## Writing

**The Sheets API cannot reject a write because the sheet changed since you read it** (Docs can). The guards narrow that window; they do not close it. So:

- **`set` with `--expect`** whenever the new value comes from the old one: `text sheets set <sheet> "Texte!B2" "<rewrite>" --expect "<exact current value>"`. A mismatch is `invalid_args` (exit 5) — re-read the cell, recompute, retry. Never drop `--expect` to make it go through.
- **Never invent a `--find`.** Take it from `sheets read` output (one cell's text; a lint excerpt is a whole row joined with commas). Matches are case-insensitive unless `--match-case`; `--entire-cell` matches whole cells.
- **An ambiguous `replace` is refused** with the matching cells listed. Narrow it (`--sheet`, `--range`, or `set` on the one cell); `--all` is for a genuine global change.
- **No match is `not_found`** (exit 4). Formulas are never searched: a value a formula computes cannot be replaced, change its inputs.
- **A `warning` in a replace result** means the API changed a different number of cells than the read counted: the sheet moved in between. Re-read and check those cells; tell the user.
- **Formulas:** `set` refuses to overwrite one unless `--overwrite-formula`. Do not pass it unless the user asked to replace the formula.
- **Values are raw by default** (`--input raw`): `=...` stays text. `--input user` parses numbers, dates and formulas like typing in Sheets.
- **Name the sheet** (`--sheet`, or `"Texte!B2"`) when the spreadsheet has several visible sheets; the CLI refuses to guess. Hidden sheets are written only when named.
- `set --clear` empties a cell. `append` adds one row after the table (each argument one cell) and pushes rows below it down.
- The write result: `applied`, `range`, `occurrences`, `cells` (A1 addresses matched), `previous` (for `set`), `updated_cells`, `warning`.

## Comments

`sheets comments` returns the same thread shape as `docs comments`: `id`, `author`, `content`, `quoted`, `resolved`, `replies[]`. `quoted` is the commented cell's value when Google reports one.

- `sheets reply <sheet> <id> "text" --resolve` answers and closes in one call; `--reopen` is the inverse.
- **There is no `sheets comment`.** A comment created through the API is not attached to a cell, and Google Sheets does not show it in the spreadsheet. Do not try to work around this with `docs comment`. Tell the user and suggest replying to an existing thread instead.

## Flags

| flag | where | meaning |
|---|---|---|
| `--service-account <path>` | all | key file (overrides config and env) |
| `--timeout <duration>` | all | per-request deadline (default 30s) |
| `--sheet`, `--range`, `--include-hidden` | `read` | see Selecting |
| `--sheet`, `--text`, `--expect`, `--overwrite-formula`, `--input raw\|user`, `--clear`, `--dry-run` | `set` | |
| `--find`, `--replace`, `--sheet`, `--range`, `--all`, `--match-case`, `--entire-cell`, `--dry-run` | `replace` | |
| `--sheet`, `--input raw\|user`, `--dry-run` | `append` | |
| `--include-resolved`, `--limit` | `comments` | |
| `--resolve`, `--reopen`, `--text` | `reply` | `--text -` reads stdin |
