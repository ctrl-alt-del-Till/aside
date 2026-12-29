package main

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// serverCodes sammelt alle festen Codes aus writeError, writeErrorErr,
// newMsg, errCode und wrapCode. Codes müssen Literale sein.
func serverCodes(t *testing.T) map[string]string {
	t.Helper()
	fset := token.NewFileSet()
	files, _ := filepath.Glob("*.go")
	codes := map[string]string{}
	argIdx := map[string]int{"writeError": 2, "writeErrorErr": 2, "newMsg": 0, "errCode": 0, "wrapCode": 0}
	valid := regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			id, ok := call.Fun.(*ast.Ident)
			if !ok {
				return true
			}
			i, ok := argIdx[id.Name]
			if !ok || len(call.Args) <= i {
				return true
			}
			pos := fset.Position(call.Pos()).String()
			lit, ok := call.Args[i].(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				if id.Name == "newMsg" || id.Name == "errCode" || id.Name == "wrapCode" {
					// Weitergereichte Codes nur innerhalb von messages.go
					if f == "messages.go" {
						return true
					}
				}
				t.Errorf("%s: %s ohne festen Code", pos, id.Name)
				return true
			}
			code, _ := strconv.Unquote(lit.Value)
			if !valid.MatchString(code) {
				t.Errorf("%s: ungültiger Code %q", pos, code)
			}
			codes[code] = pos
			return true
		})
	}
	// Feste Codes, die direkt als msg{Code: …} gebaut werden
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, _ := os.ReadFile(f)
		for _, m := range regexp.MustCompile(`msg\{Code: "([a-z0-9_]+)"`).FindAllSubmatch(b, -1) {
			codes[string(m[1])] = f
		}
	}
	codes["raw"] = "messages.go"
	return codes
}

// Jeder Servercode hat in beiden Sprachen einen Text (srv.<code>).
func TestServerCodesAreTranslated(t *testing.T) {
	codes := serverCodes(t)
	if len(codes) < 100 {
		t.Fatalf("zu wenige Codes gefunden: %d", len(codes))
	}
	for _, lang := range []string{"de", "en"} {
		b, err := os.ReadFile(filepath.Join("..", "frontend", "src", "i18n", lang+".ts"))
		if err != nil {
			t.Fatal(err)
		}
		var missing []string
		for c := range codes {
			if !strings.Contains(string(b), "'srv."+c+"':") {
				missing = append(missing, c+" ("+codes[c]+")")
			}
		}
		sort.Strings(missing)
		if len(missing) > 0 {
			t.Errorf("%s.ts: %d Codes ohne Text:\n%s", lang, len(missing), strings.Join(missing, "\n"))
		}
	}
}

// Fehlerantworten enthalten immer einen Code; verschachtelte Ursachen bleiben erhalten.
func TestErrorResponseHasCode(t *testing.T) {
	rec := httptest.NewRecorder()
	writeErrorErr(rec, 409, "sync_apply_failed", wrapCode("sync_load_failed", "Laden fehlgeschlagen", errSyncBusy))
	var body struct {
		Error  string         `json:"error"`
		Code   string         `json:"code"`
		Params map[string]any `json:"params"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Code != "sync_load_failed" || body.Error == "" {
		t.Fatalf("Antwort ohne Code: %+v", body)
	}
	detail, _ := body.Params["detail"].(map[string]any)
	if detail["code"] != "sync_busy" {
		t.Fatalf("Ursache fehlt: %+v", body.Params)
	}

	// Fehler ohne Code: nur der Ersatzcode geht an den Browser, der interne
	// Text bleibt im Log.
	rec = httptest.NewRecorder()
	writeErrorErr(rec, 500, "internal", os.ErrClosed)
	if strings.Contains(rec.Body.String(), os.ErrClosed.Error()) || !strings.Contains(rec.Body.String(), `"code":"internal"`) {
		t.Fatalf("Ersatzcode fehlt oder interner Text sichtbar: %s", rec.Body.String())
	}
}

// Alte gespeicherte Texte (reine Zeichenkette) bleiben lesbar.
func TestMsgReadsOldText(t *testing.T) {
	var p struct {
		DeleteBlocked *msg `json:"delete_blocked"`
		Reason        msg  `json:"reason"`
	}
	if err := json.Unmarshal([]byte(`{"delete_blocked":"Alter Grund","reason":"alter Text"}`), &p); err != nil {
		t.Fatal(err)
	}
	if p.DeleteBlocked == nil || p.DeleteBlocked.Text != "Alter Grund" || p.DeleteBlocked.Code != "" || p.Reason.Text != "alter Text" {
		t.Fatalf("alter Text verloren: %+v", p)
	}
	if m := storedMsg(nil, "alt"); m == nil || m.Text != "alt" || m.Code != "" {
		t.Fatalf("storedMsg: %+v", m)
	}
	if m := storedMsg([]byte(`{"code":"sync_busy","text":"x"}`), "alt"); m == nil || m.Code != "sync_busy" {
		t.Fatalf("storedMsg mit Code: %+v", m)
	}
}
