package cmd

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/KLIXPERT-io/text-cli/internal/errs"
)

// sheetsTestServer answers the calls the sheets commands make: the sheet list,
// the cells, the comment list and a reply.
type sheetsTestServer struct {
	reply map[string]any
	calls int
}

func (d *sheetsTestServer) start(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		d.calls++
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(r.URL.Path, "/replies"):
			_ = json.NewDecoder(r.Body).Decode(&d.reply)
			d.reply["id"] = "r1"
			_ = json.NewEncoder(w).Encode(d.reply)
		case strings.HasSuffix(r.URL.Path, "/comments"):
			_ = json.NewEncoder(w).Encode(map[string]any{"comments": []any{
				map[string]any{
					"id":                "c1",
					"content":           "Zu lang für eine Anzeige.",
					"author":            map[string]any{"displayName": "Ada"},
					"quotedFileContent": map[string]any{"value": "Augenlasern ohne Wartezeit"},
				},
			}})
		case r.URL.Query().Get("includeGridData") == "true":
			_ = json.NewEncoder(w).Encode(map[string]any{"sheets": []any{
				map[string]any{
					"properties": map[string]any{"sheetId": 0},
					"data": []any{map[string]any{"rowData": []any{
						rowJSON("Headline", "Beschreibung"),
						rowJSON("Augenlasern ohne Wartezeit", "Termine in dieser Woche."),
					}}},
				},
			}})
		case strings.HasPrefix(r.URL.Path, "/v4/spreadsheets/"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"spreadsheetId": testDocID,
				"properties":    map[string]any{"title": "Anzeigen"},
				"sheets": []any{
					map[string]any{"properties": map[string]any{"sheetId": 0, "title": "Texte", "sheetType": "GRID"}},
					map[string]any{"properties": map[string]any{"sheetId": 5, "title": "Lookup", "sheetType": "GRID", "hidden": true}},
				},
			})
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func rowJSON(cells ...string) map[string]any {
	values := make([]any, 0, len(cells))
	for _, c := range cells {
		values = append(values, map[string]any{"formattedValue": c})
	}
	return map[string]any{"values": values}
}

func runSheets(t *testing.T, st *State, endpoint string, args ...string) (map[string]any, string, error) {
	t.Helper()
	root, buf := newDocsTestRoot(t, st, endpoint)
	root.SetArgs(append([]string{"sheets"}, args...))
	err := root.Execute()
	out := buf.String()
	var env map[string]any
	if err == nil && st.OutputFormat == "json" {
		if jsonErr := json.Unmarshal([]byte(out), &env); jsonErr != nil {
			t.Fatalf("decode output %q: %v", out, jsonErr)
		}
	}
	return env, out, err
}

func TestSheetsReadEmitsTheEnvelope(t *testing.T) {
	srv := &sheetsTestServer{}
	env, _, err := runSheets(t, &State{}, srv.start(t), "read", "https://docs.google.com/spreadsheets/d/"+testDocID+"/edit#gid=5")
	if err != nil {
		t.Fatalf("sheets read: %v", err)
	}
	data := env["data"].(map[string]any)
	want := "| Headline | Beschreibung |\n| --- | --- |\n| Augenlasern ohne Wartezeit | Termine in dieser Woche. |"
	if data["content"] != want {
		t.Fatalf("content = %q, want %q", data["content"], want)
	}
	if data["title"] != "Anzeigen" || data["spreadsheet_id"] != testDocID {
		t.Errorf("data = %v", data)
	}
	meta := env["meta"].(map[string]any)
	if meta["provider"] != sheetsProvider || meta["api_calls"].(float64) != 2 {
		t.Errorf("meta = %v, want provider gsheets and 2 calls", meta)
	}
	// The hidden sheet is listed but not read.
	sheets := data["sheets"].([]any)
	if len(sheets) != 2 || sheets[1].(map[string]any)["read"] != false {
		t.Errorf("sheets = %v", sheets)
	}
}

func TestSheetsReadTextOutputIsPipeSafe(t *testing.T) {
	srv := &sheetsTestServer{}
	_, out, err := runSheets(t, &State{OutputFormat: "text"}, srv.start(t), "read", testDocID)
	if err != nil {
		t.Fatalf("sheets read: %v", err)
	}
	if !strings.HasPrefix(out, "| Headline |") {
		t.Fatalf("text output = %q, want the table and nothing else", out)
	}
}

func TestSheetsCommentsAndReply(t *testing.T) {
	srv := &sheetsTestServer{}
	endpoint := srv.start(t)

	env, _, err := runSheets(t, &State{}, endpoint, "comments", testDocID)
	if err != nil {
		t.Fatalf("sheets comments: %v", err)
	}
	comments := env["data"].(map[string]any)["comments"].([]any)
	if len(comments) != 1 || comments[0].(map[string]any)["quoted"] != "Augenlasern ohne Wartezeit" {
		t.Fatalf("comments = %v", comments)
	}

	if _, _, err := runSheets(t, &State{}, endpoint, "reply", testDocID, "c1", "gekürzt", "--resolve"); err != nil {
		t.Fatalf("sheets reply: %v", err)
	}
	if srv.reply["action"] != "resolve" || srv.reply["content"] != "gekürzt" {
		t.Fatalf("reply sent = %v", srv.reply)
	}
}

func TestSheetsRejectsADocument(t *testing.T) {
	srv := &sheetsTestServer{}
	_, _, err := runSheets(t, &State{}, srv.start(t), "read", "https://docs.google.com/document/d/"+testDocID+"/edit")
	e, ok := err.(*errs.E)
	if !ok || e.Code != errs.CodeInvalidArgs || !strings.Contains(e.Hint, "text docs") {
		t.Fatalf("error = %v, want invalid_args pointing at text docs", err)
	}
	if srv.calls != 0 {
		t.Errorf("calls = %d, want none: a wrong URL is refused before any request", srv.calls)
	}
}

func TestSheetsWhoamiPrintsTheAddressToShareWith(t *testing.T) {
	srv := &sheetsTestServer{}
	_, out, err := runSheets(t, &State{OutputFormat: "text"}, srv.start(t), "whoami")
	if err != nil {
		t.Fatalf("sheets whoami: %v", err)
	}
	if strings.TrimSpace(out) != "text-cli@p.iam.gserviceaccount.com" {
		t.Fatalf("output = %q, want just the address", out)
	}
}
