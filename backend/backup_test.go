package main

import (
	"bytes"
	"encoding/csv"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

func TestCSVSafeText(t *testing.T) {
	cases := map[string]string{
		"":           "",
		"Abba":       "Abba",
		"=SUM(A1)":   "'=SUM(A1)",
		"+49 123":    "'+49 123",
		"-Notiz":     "'-Notiz",
		"@cmd":       "'@cmd",
		"\tTab":      "'\tTab",
		"\rCR":       "'\rCR",
		"A=B":        "A=B",
		"Ärzte, Die": "Ärzte, Die",
		"'schon da":  "'schon da",
	}
	for in, want := range cases {
		if got := csvSafeText(in); got != want {
			t.Errorf("csvSafeText(%q) = %q, erwartet %q", in, got, want)
		}
	}
}

func TestCSVSeparator(t *testing.T) {
	for in, want := range map[string]rune{"": ';', "semicolon": ';', "comma": ',', "tab": '\t'} {
		got, err := csvSeparator(in)
		if err != nil || got != want {
			t.Errorf("csvSeparator(%q) = %q, %v", in, got, err)
		}
	}
	if _, err := csvSeparator("pipe"); err == nil {
		t.Error("unbekanntes Trennzeichen muss Fehler liefern")
	}
}

func f64(v float64) *float64 { return &v }
func i64(v int64) *int64     { return &v }

func sampleItem() CollectionItem {
	year := 1977
	date := "2024-03-01"
	folder, rating := 1, 4
	it := CollectionItem{
		ID: "11111111-1111-1111-1111-111111111111", Artist: "=HYPERLINK(\"x\")", Title: "Rumours",
		MediaType: "vinyl", DiscCount: 1, ReleaseYear: &year, Country: "Deutschland",
		Genres: []string{"Rock", "Pop"}, Styles: []string{}, Folders: []string{"Lounge", "Favoriten"},
		PurchasePrice: f64(12.5), EstimatedValue: f64(-3.25), PurchaseDate: &date,
		DiscogsReleaseID: i64(123456), ShelfLocation: "Regal links / Fach 2",
		Notes: "-erste Zeile; mit Semikolon\nzweite Zeile", CreatedAt: time.Date(2024, 3, 1, 23, 30, 0, 0, time.UTC),
		DiscogsInstanceID: i64(998877), DiscogsFolderID: &folder, DiscogsRating: &rating,
		DiscogsFields: map[string]string{"1": "Very Good Plus (VG+)", "4": "=gefährlich"},
	}
	computeProfitLoss(&it)
	return it
}

func parseCSV(t *testing.T, data []byte, sep rune) [][]string {
	t.Helper()
	if !bytes.HasPrefix(data, []byte{0xEF, 0xBB, 0xBF}) {
		t.Fatal("BOM fehlt")
	}
	r := csv.NewReader(bytes.NewReader(data[3:]))
	r.Comma = sep
	recs, err := r.ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	return recs
}

func colIndex(t *testing.T, header []string, name string) int {
	t.Helper()
	for i, h := range header {
		if h == name {
			return i
		}
	}
	t.Fatalf("Spalte %q fehlt", name)
	return -1
}

func TestWriteCollectionCSVSemicolon(t *testing.T) {
	var buf bytes.Buffer
	if err := writeCollectionCSV(&buf, []CollectionItem{sampleItem()}, ';', csvMeta{Folders: map[int]string{1: "Uncategorized"}, Fields: []dcField{{ID: 1, Name: "Media Condition"}, {ID: 4, Name: "Eigenes Feld"}}}); err != nil {
		t.Fatal(err)
	}
	recs := parseCSV(t, buf.Bytes(), ';')
	if len(recs) != 2 {
		t.Fatalf("erwartet 2 Zeilen, %d", len(recs))
	}
	h, row := recs[0], recs[1]
	for _, need := range []string{"Standort", "Gruppen", "Discogs-Release-ID", "Hinzugefügt am", "Künstler", "Titel", "Discogs-Instanz-ID", "Discogs-Ordner", "Bewertung", "Discogs: Media Condition"} {
		colIndex(t, h, need)
	}
	check := func(col, want string) {
		t.Helper()
		if got := row[colIndex(t, h, col)]; got != want {
			t.Errorf("%s = %q, erwartet %q", col, got, want)
		}
	}
	check("Künstler", "'=HYPERLINK(\"x\")")
	check("Notizen", "'-erste Zeile; mit Semikolon\nzweite Zeile")
	check("Kaufpreis", "12,50")
	check("Schätzwert", "-3,25") // Zahl: kein Formelschutz
	check("Gewinn / Verlust", "-15,75")
	check("Standort", "Regal links / Fach 2")
	check("Gruppen", "Lounge | Favoriten")
	check("Discogs-Instanz-ID", "998877")
	check("Discogs-Ordner", "Uncategorized")
	check("Bewertung", "4")
	check("Discogs: Media Condition", "Very Good Plus (VG+)")
	check("Discogs: Eigenes Feld", "'=gefährlich")
	check("Discogs-Status", "verknüpft")
	check("Discogs-Release-ID", "123456")
	check("Hinzugefügt am", "2024-03-02 00:30:00") // Europe/Berlin
	check("Jahr", "1977")
	check("Signiert", "Nein")
}

func TestWriteCollectionCSVCommaUsesDecimalPoint(t *testing.T) {
	var buf bytes.Buffer
	if err := writeCollectionCSV(&buf, []CollectionItem{sampleItem()}, ',', csvMeta{}); err != nil {
		t.Fatal(err)
	}
	recs := parseCSV(t, buf.Bytes(), ',')
	if got := recs[1][colIndex(t, recs[0], "Kaufpreis")]; got != "12.50" {
		t.Errorf("Kaufpreis = %q", got)
	}
	if got := recs[1][colIndex(t, recs[0], "Schätzwert")]; got != "-3.25" {
		t.Errorf("Schätzwert = %q", got)
	}
}

func TestClassifyBackupName(t *testing.T) {
	good := []string{"aside-2026-12-28.json", "aside-2026-12-28.csv", "aside-vor-wiederherstellung-2026-12-28-033000.json"}
	bad := []string{
		"", "..", "../aside-2026-12-28.json", "aside-2026-12-28.json/..", "aside-2026-12-28.json.bak",
		"aside-2026-13-45.json", "aside-2026-12-28.exe", "/etc/passwd", "aside-2026-12-28.json\x00",
		"Aside-2026-12-28.json", "aside-vor-wiederherstellung-2026-12-28.json", ".tmp-123",
		"aside-2026-12-28..json", `aside-2026-12-28\..\x.json`,
	}
	for _, n := range good {
		if _, _, ok := classifyBackupName(n); !ok {
			t.Errorf("%q sollte gültig sein", n)
		}
	}
	for _, n := range bad {
		if _, _, ok := classifyBackupName(n); ok {
			t.Errorf("%q sollte ungültig sein", n)
		}
	}
}

func TestNextBackupRun(t *testing.T) {
	loc := backupLocation
	cases := []struct{ now, want time.Time }{
		{time.Date(2026, 12, 28, 1, 0, 0, 0, loc), time.Date(2026, 12, 28, 3, 30, 0, 0, loc)},
		{time.Date(2026, 12, 28, 3, 30, 0, 0, loc), time.Date(2026, 12, 29, 3, 30, 0, 0, loc)},
		{time.Date(2026, 12, 28, 22, 0, 0, 0, loc), time.Date(2026, 12, 29, 3, 30, 0, 0, loc)},
		// Umstellung auf Sommerzeit am 29.03.2026: 03:30 Uhr gibt es, 02:xx nicht.
		{time.Date(2026, 3, 28, 12, 0, 0, 0, loc), time.Date(2026, 3, 29, 3, 30, 0, 0, loc)},
	}
	for _, c := range cases {
		if got := nextBackupRun(c.now); !got.Equal(c.want) {
			t.Errorf("nextBackupRun(%v) = %v, erwartet %v", c.now, got, c.want)
		}
	}
}

func TestPruneBackups(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 28, 3, 30, 0, 0, backupLocation)
	touch := func(name string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	day := func(offset int) string { return now.AddDate(0, 0, -offset).Format("2006-01-02") }

	// Fall 1: tägliche Sicherungen der letzten 40 Tage, 8 Sicherungen vor
	// einer Änderung (alt und neu gemischt).
	for i := 0; i < 40; i++ {
		touch("aside-" + day(i) + ".json")
		touch("aside-" + day(i) + ".csv")
	}
	pre := func(kind string, offset int) string { return "aside-vor-" + kind + "-" + day(offset) + "-120000.json" }
	for i, kind := range []string{"abgleich", "wiederherstellung", "neueinlesen", "verwerfen", "abgleich", "abgleich", "verwerfen", "abgleich"} {
		touch(pre(kind, []int{0, 1, 2, 3, 60, 61, 62, 63}[i]))
	}
	touch("fremde-datei.json")
	touch("aside-alt.json")

	if _, err := pruneBackups(dir, now, ""); err != nil {
		t.Fatal(err)
	}
	left := listNames(t, dir)
	for i := 0; i <= 14; i++ {
		for _, ext := range []string{".json", ".csv"} {
			if !contains(left, "aside-"+day(i)+ext) {
				t.Errorf("Tag -%d (%s) wurde gelöscht", i, ext)
			}
		}
	}
	for i := 15; i < 40; i++ {
		if contains(left, "aside-"+day(i)+".json") || contains(left, "aside-"+day(i)+".csv") {
			t.Errorf("Tag -%d hätte gelöscht werden müssen", i)
		}
	}
	if !contains(left, "fremde-datei.json") || !contains(left, "aside-alt.json") {
		t.Error("fremde Dateien dürfen nie gelöscht werden")
	}
	// Vor einer Änderung: die 5 neuesten bleiben, auch die 60 Tage alte.
	for _, n := range []string{pre("abgleich", 0), pre("wiederherstellung", 1), pre("neueinlesen", 2), pre("verwerfen", 3), pre("abgleich", 60)} {
		if !contains(left, n) {
			t.Errorf("%s gehört zu den 5 neuesten und muss bleiben", n)
		}
	}
	for _, n := range []string{pre("abgleich", 61), pre("verwerfen", 62), pre("abgleich", 63)} {
		if contains(left, n) {
			t.Errorf("%s hätte gelöscht werden müssen", n)
		}
	}

	// Fall 2: Server stand lange still. Nur alte Sicherungen vorhanden:
	// die 7 neuesten bleiben trotzdem.
	dir2 := t.TempDir()
	dir = dir2
	for i := 100; i < 112; i++ {
		touch("aside-" + day(i) + ".json")
		touch("aside-" + day(i) + ".csv")
	}
	if _, err := pruneBackups(dir2, now, ""); err != nil {
		t.Fatal(err)
	}
	left = listNames(t, dir2)
	if len(left) != 14 {
		t.Fatalf("erwartet 7 Tage (14 Dateien), übrig: %v", left)
	}
	for i := 100; i < 107; i++ {
		if !contains(left, "aside-"+day(i)+".json") || !contains(left, "aside-"+day(i)+".csv") {
			t.Errorf("Tag -%d hätte als eine der 7 neuesten bleiben müssen", i)
		}
	}

	// Fall 3: Die gerade angelegte Sicherung bleibt immer, auch wenn 5 neuere
	// (z. B. nach einer Zeitumstellung) vorhanden sind.
	dir3 := t.TempDir()
	dir = dir3
	for i := 1; i <= 5; i++ {
		touch("aside-vor-abgleich-" + now.AddDate(0, 0, i).Format("2006-01-02") + "-120000.json")
	}
	fresh := pre("verwerfen", 0)
	touch(fresh)
	if _, err := pruneBackups(dir3, now, fresh); err != nil {
		t.Fatal(err)
	}
	if left := listNames(t, dir3); len(left) != 6 || !contains(left, fresh) {
		t.Fatalf("gerade angelegte Sicherung: %v", left)
	}
}

func TestWriteFileAtomicPermissions(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "sub")
	if err := writeFileAtomic(dir, "aside-2026-12-28.json", []byte("{}")); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(filepath.Join(dir, "aside-2026-12-28.json"))
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Errorf("Rechte %v, erwartet 0600", st.Mode().Perm())
	}
	for _, n := range listNames(t, dir) {
		if strings.HasPrefix(n, ".tmp-") {
			t.Errorf("temporäre Datei übrig: %s", n)
		}
	}
}

func listNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	sort.Strings(out)
	return out
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
