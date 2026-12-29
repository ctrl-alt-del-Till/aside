package main

import (
	"encoding/json"
	"errors"
	"net/http"
)

// msg ist ein Servertext als Code mit Werten. Die Oberfläche übersetzt anhand
// des Codes (frontend/src/i18n, Schlüssel srv.<code>); Text ist der deutsche
// Ersatz für Logs und für Codes, die die Oberfläche nicht kennt. Werte dürfen
// selbst msg sein (z. B. die Ursache eines Fehlers).
type msg struct {
	Code   string         `json:"code"`
	Params map[string]any `json:"params,omitempty"`
	Text   string         `json:"text"`
}

// newMsg baut eine Meldung; kv sind Paare aus Name und Wert.
func newMsg(code, text string, kv ...any) msg {
	m := msg{Code: code, Text: text}
	if len(kv) > 0 {
		m.Params = map[string]any{}
		for i := 0; i+1 < len(kv); i += 2 {
			if k, ok := kv[i].(string); ok {
				m.Params[k] = kv[i+1]
			}
		}
	}
	return m
}

// UnmarshalJSON liest auch alte gespeicherte Texte (reine Zeichenkette).
func (m *msg) UnmarshalJSON(b []byte) error {
	var s string
	if json.Unmarshal(b, &s) == nil {
		*m = msg{Text: s}
		return nil
	}
	type plain msg
	return json.Unmarshal(b, (*plain)(m))
}

func (m msg) IsZero() bool { return m.Code == "" && m.Text == "" }

// jsonOrNull liefert die Meldung für eine JSONB-Spalte (NULL, wenn leer).
func (m msg) jsonOrNull() []byte {
	if m.IsZero() {
		return nil
	}
	b, _ := json.Marshal(m)
	return b
}

// msgFromJSON liest eine gespeicherte Meldung; nil, wenn keine da ist.
func msgFromJSON(b []byte) *msg {
	if len(b) == 0 {
		return nil
	}
	var m msg
	if json.Unmarshal(b, &m) != nil || m.IsZero() {
		return nil
	}
	return &m
}

// storedMsg: gespeicherte Meldung mit Code; alte Zeilen haben nur den Text,
// der dann unverändert erscheint. nil, wenn beides leer ist.
func storedMsg(b []byte, text string) *msg {
	if m := msgFromJSON(b); m != nil {
		return m
	}
	if text == "" {
		return nil
	}
	return &msg{Text: text}
}

// codedError ist ein Fehler mit Code. Error() liefert den deutschen Text.
type codedError struct {
	m     msg
	cause error
}

func (e *codedError) Error() string { return e.m.Text }
func (e *codedError) Unwrap() error { return e.cause }

func errCode(code, text string, kv ...any) error {
	return &codedError{m: newMsg(code, text, kv...)}
}

// wrapCode: Fehler mit eigener Meldung und der Ursache als Wert "detail".
// Der Text lautet "<text>: <Ursache>".
func wrapCode(code, text string, cause error, kv ...any) error {
	m := newMsg(code, text+": "+cause.Error(), append(kv, "detail", msgOf(cause))...)
	return &codedError{m: m, cause: cause}
}

// msgOf liefert die Meldung eines Fehlers. Fehler ohne Code erscheinen mit
// ihrem Text unverändert (Code "raw").
func msgOf(err error) msg {
	if err == nil {
		return msg{}
	}
	var ce *codedError
	if errors.As(err, &ce) {
		return ce.m
	}
	return msg{Code: "raw", Params: map[string]any{"text": err.Error()}, Text: err.Error()}
}

type apiError struct {
	Error  string         `json:"error"`
	Code   string         `json:"code"`
	Params map[string]any `json:"params,omitempty"`
}

// writeError schreibt eine Fehlerantwort mit festem Code.
func writeError(w http.ResponseWriter, status int, code, text string) {
	writeErrorMsg(w, status, msg{Code: code, Text: text})
}

func writeErrorMsg(w http.ResponseWriter, status int, m msg) {
	writeJSON(w, status, apiError{Error: m.Text, Code: m.Code, Params: m.Params})
}

// writeErrorErr: Fehler mit Code unverändert, sonst fallback mit der Ursache.
func writeErrorErr(w http.ResponseWriter, status int, fallback string, err error) {
	var ce *codedError
	if errors.As(err, &ce) {
		writeErrorMsg(w, status, ce.m)
		return
	}
	writeErrorMsg(w, status, newMsg(fallback, err.Error(), "detail", msgOf(err)))
}
