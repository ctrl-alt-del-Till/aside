package main

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

// CSV-Export der Sammlung.
//
// - UTF-8 mit BOM, damit Excel Umlaute richtig anzeigt.
// - Trennzeichen wählbar. Standard ist Semikolon für deutsches Excel.
// - Beim Semikolon werden Dezimalzahlen mit Komma geschrieben, sonst mit Punkt.
// - Textzellen, die mit =, +, -, @ (oder Tab/CR) beginnen, bekommen ein
//   vorangestelltes Apostroph, damit Tabellenprogramme sie nicht als Formel
//   ausführen. Zahlen werden nie verändert, damit negative Werte Zahlen bleiben.
//
// Spätere Phasen ergänzen hier ihre Spalten (instance_id, Bewertung,
// Discogs-Felder, eigene Felder).

// csvSeparator wandelt den Query-Parameter in ein Trennzeichen um.
func csvSeparator(param string) (rune, error) {
	switch strings.ToLower(strings.TrimSpace(param)) {
	case "", "semicolon", "semikolon", ";":
		return ';', nil
	case "comma", "komma", ",":
		return ',', nil
	case "tab", "\t":
		return '\t', nil
	}
	return 0, fmt.Errorf("unbekanntes Trennzeichen %q", param)
}

// csvSafeText schützt eine Textzelle gegen Ausführung als Formel.
func csvSafeText(s string) string {
	if s == "" {
		return s
	}
	switch s[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + s
	}
	return s
}

type csvColumn struct {
	header string
	// text: Wert ist frei eingegebener oder übernommener Text und wird gegen
	// Formeln abgesichert. Zahlen, Datumswerte und Ja/Nein nicht.
	text  bool
	value func(it *CollectionItem) string
}

var csvTimeZone = mustLoadLocation("Europe/Berlin")

// csvMeta: Namen der Discogs-Ordner und Felddefinitionen für die Spalten.
type csvMeta struct {
	Lang    string // "en": englische Spaltenköpfe, sonst deutsch
	Folders map[int]string
	Fields  []dcField
	// Eigene Felder (nur aktive), Reihenfolge wie in den Einstellungen
	Custom []customField
}

func loadCSVMeta(ctx context.Context, db dbConn, uid string) (csvMeta, error) {
	m := csvMeta{Folders: map[int]string{}}
	rows, err := db.Query(ctx, `SELECT folder_id, name FROM discogs_folders WHERE user_id = $1`, uid)
	if err != nil {
		return m, err
	}
	for rows.Next() {
		var id int
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			rows.Close()
			return m, err
		}
		m.Folders[id] = name
	}
	rows.Close()
	rows, err = db.Query(ctx, `SELECT field_id, name FROM discogs_fields WHERE user_id = $1 ORDER BY position, field_id`, uid)
	if err != nil {
		return m, err
	}
	for rows.Next() {
		var f dcField
		if err := rows.Scan(&f.ID, &f.Name); err != nil {
			rows.Close()
			return m, err
		}
		m.Fields = append(m.Fields, f)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return m, err
	}
	rows, err = db.Query(ctx, `SELECT id::text, name, type, options FROM custom_fields
		WHERE user_id = $1 AND deleted_at IS NULL ORDER BY position, created_at, id`, uid)
	if err != nil {
		return m, err
	}
	defer rows.Close()
	for rows.Next() {
		var f customField
		var opts []byte
		if err := rows.Scan(&f.ID, &f.Name, &f.Type, &opts); err != nil {
			return m, err
		}
		_ = json.Unmarshal(opts, &f.Options)
		m.Custom = append(m.Custom, f)
	}
	return m, rows.Err()
}

// csvHeaderEN: englische Spaltenköpfe (Export in der gewählten Sprache).
// Die tägliche Sicherung bleibt deutsch. Jede deutsche Spalte braucht einen
// Eintrag (Test TestCSVHeadersEnglish).
var csvHeaderEN = map[string]string{
	"Künstler": "Artist", "Künstler (Sortierung)": "Artist (sort)", "Titel": "Title", "Medium": "Medium",
	"Anzahl Tonträger": "Number of discs", "Format": "Format", "Größe": "Size", "Drehzahl": "Speed",
	"Jahr": "Year", "Erstveröffentlichung": "Original release", "Land": "Country", "Label": "Label",
	"Katalognummer": "Catalogue number", "Matrix / Runout": "Matrix / runout", "Barcode": "Barcode",
	"Genres": "Genres", "Stile": "Styles", "Formatdetails": "Format details", "Ausführung": "Edition",
	"Tracklist": "Tracklist", "Discogs-Barcodes": "Discogs barcodes", "Discogs-Matrix": "Discogs matrix",
	"Zustand Tonträger": "Media condition", "Zustand Hülle": "Sleeve condition", "Signiert": "Signed",
	"Signiert von": "Signed by", "Standort": "Location", "Gruppen": "Groups", "Kaufpreis": "Purchase price",
	"Kaufwährung": "Purchase currency", "Kaufdatum": "Purchase date", "Gekauft bei": "Bought from",
	"Schätzwert": "Estimated value", "Wert niedrig": "Value low", "Wert Median": "Value median",
	"Wert hoch": "Value high", "Wertwährung": "Value currency", "Gewinn / Verlust": "Profit / loss",
	"Wert gesperrt": "Value locked", "Wiedergaben": "Plays", "Zuletzt gespielt": "Last played",
	"Discogs-Release-ID": "Discogs release ID", "Discogs-Master-ID": "Discogs master ID",
	"Discogs-URL": "Discogs URL", "Discogs-Instanz-ID": "Discogs instance ID", "Discogs-Ordner": "Discogs folder",
	"Bewertung": "Rating", "Bei Discogs hinzugefügt": "Added at Discogs", "Discogs-Status": "Discogs status",
	"Hinzugefügt am": "Added on", "Geändert am": "Changed on", "Notizen": "Notes", "Interne ID": "Internal ID",
}

func csvColumns(decimalComma bool, meta csvMeta) []csvColumn {
	num := func(f *float64) string {
		if f == nil {
			return ""
		}
		s := strconv.FormatFloat(*f, 'f', 2, 64)
		if decimalComma {
			s = strings.Replace(s, ".", ",", 1)
		}
		return s
	}
	intPtr := func(i *int) string {
		if i == nil {
			return ""
		}
		return strconv.Itoa(*i)
	}
	int64Ptr := func(i *int64) string {
		if i == nil {
			return ""
		}
		return strconv.FormatInt(*i, 10)
	}
	en := meta.Lang == "en"
	pick := func(de, eng string) string {
		if en {
			return eng
		}
		return de
	}
	yesNo := func(b bool) string {
		if b {
			return pick("Ja", "Yes")
		}
		return pick("Nein", "No")
	}
	ts := func(t *time.Time) string {
		if t == nil || t.IsZero() {
			return ""
		}
		return t.In(csvTimeZone).Format("2006-01-02 15:04:05")
	}
	str := func(s *string) string {
		if s == nil {
			return ""
		}
		return *s
	}
	head := func(h string) string {
		if e, ok := csvHeaderEN[h]; ok && en {
			return e
		}
		return h
	}
	text := func(h string, f func(it *CollectionItem) string) csvColumn {
		return csvColumn{header: head(h), text: true, value: f}
	}
	plain := func(h string, f func(it *CollectionItem) string) csvColumn {
		return csvColumn{header: head(h), value: f}
	}

	base := []csvColumn{
		text("Künstler", func(it *CollectionItem) string { return it.Artist }),
		text("Künstler (Sortierung)", func(it *CollectionItem) string { return it.ArtistSort }),
		text("Titel", func(it *CollectionItem) string { return it.Title }),
		text("Medium", func(it *CollectionItem) string { return it.MediaType }),
		plain("Anzahl Tonträger", func(it *CollectionItem) string { return strconv.Itoa(it.DiscCount) }),
		text("Format", func(it *CollectionItem) string { return it.ReleaseFormat }),
		text("Größe", func(it *CollectionItem) string { return it.VinylSize }),
		text("Drehzahl", func(it *CollectionItem) string { return it.RPM }),
		plain("Jahr", func(it *CollectionItem) string { return intPtr(it.ReleaseYear) }),
		plain("Erstveröffentlichung", func(it *CollectionItem) string { return intPtr(it.OriginalYear) }),
		text("Land", func(it *CollectionItem) string {
			if it.DiscogsInstanceID != nil && it.DiscogsDetails != nil && it.DiscogsDetails.Country != "" {
				return it.DiscogsDetails.Country
			}
			return it.Country
		}),
		text("Label", func(it *CollectionItem) string { return it.Label }),
		text("Katalognummer", func(it *CollectionItem) string { return it.CatalogNumber }),
		text("Matrix / Runout", func(it *CollectionItem) string { return it.MatrixRunout }),
		text("Barcode", func(it *CollectionItem) string { return it.Barcode }),
		text("Genres", func(it *CollectionItem) string { return strings.Join(it.Genres, ", ") }),
		text("Stile", func(it *CollectionItem) string { return strings.Join(it.Styles, ", ") }),
		text("Formatdetails", func(it *CollectionItem) string {
			if it.DiscogsInstanceID != nil && it.DiscogsDetails != nil && len(it.DiscogsDetails.Formats) > 0 {
				return it.DiscogsDetails.formatText()
			}
			return it.FormatDetails
		}),
		text("Ausführung", func(it *CollectionItem) string {
			if it.DiscogsDetails != nil {
				return it.DiscogsDetails.editionText()
			}
			return ""
		}),
		text("Tracklist", func(it *CollectionItem) string {
			var parts []string
			if it.DiscogsInstanceID != nil && it.DiscogsDetails != nil && len(it.DiscogsDetails.Tracklist) > 0 {
				for _, t := range it.DiscogsDetails.Tracklist {
					if t.Type == "" || t.Type == "track" {
						parts = append(parts, strings.TrimSpace(t.Position+" "+t.Title))
					}
				}
			} else {
				for _, t := range it.Tracklist {
					parts = append(parts, strings.TrimSpace(t.Position+" "+t.Title))
				}
			}
			return strings.Join(parts, " | ")
		}),
		text("Discogs-Barcodes", func(it *CollectionItem) string {
			if it.DiscogsDetails == nil {
				return ""
			}
			return strings.Join(it.DiscogsDetails.identifierValues("Barcode"), " | ")
		}),
		text("Discogs-Matrix", func(it *CollectionItem) string {
			if it.DiscogsDetails == nil {
				return ""
			}
			return strings.Join(it.DiscogsDetails.identifierValues("matrix"), " | ")
		}),
		text("Zustand Tonträger", func(it *CollectionItem) string { return it.MediaCondition }),
		text("Zustand Hülle", func(it *CollectionItem) string { return it.SleeveCondition }),
		plain("Signiert", func(it *CollectionItem) string { return yesNo(it.IsSigned) }),
		text("Signiert von", func(it *CollectionItem) string { return it.SignedBy }),
		text("Standort", func(it *CollectionItem) string { return it.ShelfLocation }),
		text("Gruppen", func(it *CollectionItem) string { return strings.Join(it.Folders, " | ") }),
		plain("Kaufpreis", func(it *CollectionItem) string { return num(it.PurchasePrice) }),
		text("Kaufwährung", func(it *CollectionItem) string { return it.PurchaseCurrency }),
		plain("Kaufdatum", func(it *CollectionItem) string { return str(it.PurchaseDate) }),
		text("Gekauft bei", func(it *CollectionItem) string { return it.PurchaseSource }),
		plain("Schätzwert", func(it *CollectionItem) string { return num(it.EstimatedValue) }),
		plain("Wert niedrig", func(it *CollectionItem) string { return num(it.ValueLow) }),
		plain("Wert Median", func(it *CollectionItem) string { return num(it.ValueMedian) }),
		plain("Wert hoch", func(it *CollectionItem) string { return num(it.ValueHigh) }),
		text("Wertwährung", func(it *CollectionItem) string { return it.ValueCurrency }),
		plain("Gewinn / Verlust", func(it *CollectionItem) string { return num(it.ProfitLoss) }),
		plain("Wert gesperrt", func(it *CollectionItem) string { return yesNo(it.LockValue) }),
		plain("Wiedergaben", func(it *CollectionItem) string { return strconv.Itoa(it.PlayCount) }),
		plain("Zuletzt gespielt", func(it *CollectionItem) string { return ts(it.LastPlayedAt) }),
		plain("Discogs-Release-ID", func(it *CollectionItem) string { return int64Ptr(it.DiscogsReleaseID) }),
		plain("Discogs-Master-ID", func(it *CollectionItem) string { return int64Ptr(it.DiscogsMasterID) }),
		text("Discogs-URL", func(it *CollectionItem) string { return it.DiscogsURL }),
		plain("Discogs-Instanz-ID", func(it *CollectionItem) string { return int64Ptr(it.DiscogsInstanceID) }),
		text("Discogs-Ordner", func(it *CollectionItem) string {
			if it.DiscogsFolderID == nil {
				return ""
			}
			if n, ok := meta.Folders[*it.DiscogsFolderID]; ok {
				return n
			}
			return strconv.Itoa(*it.DiscogsFolderID)
		}),
		plain("Bewertung", func(it *CollectionItem) string { return intPtr(it.DiscogsRating) }),
		plain("Bei Discogs hinzugefügt", func(it *CollectionItem) string { return ts(it.DiscogsDateAdded) }),
		plain("Discogs-Status", func(it *CollectionItem) string {
			switch {
			case it.DiscogsInstanceID != nil:
				return pick("verknüpft", "linked")
			case it.DiscogsKeepLocal:
				return pick("nur lokal", "local only")
			case it.DiscogsPendingSince != nil:
				return pick("wartet auf Discogs", "waiting for Discogs")
			case it.DiscogsLocalOnlySince != nil:
				return pick("nicht bei Discogs", "not at Discogs")
			}
			return ""
		}),
		plain("Hinzugefügt am", func(it *CollectionItem) string { return ts(&it.CreatedAt) }),
		plain("Geändert am", func(it *CollectionItem) string { return ts(&it.UpdatedAt) }),
		text("Notizen", func(it *CollectionItem) string { return it.Notes }),
		plain("Interne ID", func(it *CollectionItem) string { return it.ID }),
	}
	// Eine Spalte je Discogs-Feld (auch eigene Felder), Reihenfolge wie bei Discogs.
	cols := base
	for _, f := range meta.Fields {
		key := strconv.Itoa(f.ID)
		cols = append(cols, text("Discogs: "+f.Name, func(it *CollectionItem) string { return it.DiscogsFields[key] }))
	}
	// Eine Spalte je eigenem Feld (nur in aside). Heißt ein Feld wie eine
	// vorhandene Spalte, bekommt die Spalte einen eindeutigen Namen.
	taken := map[string]bool{}
	for _, c := range cols {
		taken[strings.ToLower(c.header)] = true
	}
	for i := range meta.Custom {
		f := meta.Custom[i]
		header := f.Name
		if taken[strings.ToLower(header)] {
			header = f.Name + pick(" (eigenes Feld)", " (custom field)")
			for n := 2; taken[strings.ToLower(header)]; n++ {
				header = fmt.Sprintf("%s%s %d", f.Name, pick(" (eigenes Feld)", " (custom field)"), n)
			}
		}
		taken[strings.ToLower(header)] = true
		col := csvColumn{header: header, text: f.Type == cfText || f.Type == cfSelect}
		col.value = func(it *CollectionItem) string {
			raw, ok := it.CustomValues[f.ID]
			if !ok {
				return "" // nicht angegeben
			}
			switch f.Type {
			case cfNumber:
				var v float64
				if json.Unmarshal(raw, &v) != nil {
					return ""
				}
				s := strconv.FormatFloat(v, 'f', -1, 64)
				if decimalComma {
					s = strings.Replace(s, ".", ",", 1)
				}
				return s
			case cfBool:
				var b bool
				if json.Unmarshal(raw, &b) != nil {
					return ""
				}
				return yesNo(b)
			case cfSelect:
				var id string
				_ = json.Unmarshal(raw, &id)
				for _, o := range f.Options {
					if o.ID == id {
						return o.Label
					}
				}
				return ""
			default: // Text, Datum (JJJJ-MM-TT)
				var s string
				_ = json.Unmarshal(raw, &s)
				return s
			}
		}
		cols = append(cols, col)
	}
	return cols
}

// writeCollectionCSV schreibt BOM, Kopfzeile und eine Zeile je Exemplar.
func writeCollectionCSV(w io.Writer, items []CollectionItem, sep rune, meta csvMeta) error {
	if _, err := w.Write([]byte{0xEF, 0xBB, 0xBF}); err != nil {
		return err
	}
	cols := csvColumns(sep == ';', meta)
	cw := csv.NewWriter(w)
	cw.Comma = sep
	cw.UseCRLF = true

	header := make([]string, len(cols))
	for i, c := range cols {
		// Spaltenköpfe stammen teils aus Feldnamen und werden ebenfalls abgesichert.
		header[i] = csvSafeText(c.header)
	}
	if err := cw.Write(header); err != nil {
		return err
	}
	row := make([]string, len(cols))
	for i := range items {
		it := &items[i]
		for j, c := range cols {
			v := c.value(it)
			if c.text {
				v = csvSafeText(v)
			}
			row[j] = v
		}
		if err := cw.Write(row); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

// loadExportItems lädt alle Exemplare eines Nutzers in Exportreihenfolge.
func loadExportItems(ctx context.Context, db dbConn, uid string) ([]CollectionItem, error) {
	rows, err := db.Query(ctx, `
		SELECT `+selectItemCols+`
		FROM collection_items
		WHERE user_id = $1
		ORDER BY REGEXP_REPLACE(LOWER(artist), '^(the|a|an)\s+', '') ASC, release_year ASC NULLS LAST, REGEXP_REPLACE(LOWER(title), '^(the|a|an)\s+', '') ASC, id ASC
	`, uid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]CollectionItem, 0)
	for rows.Next() {
		it, err := scanCollectionRow(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, *it)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	if err := attachReleaseDetails(ctx, db, items, time.Now()); err != nil {
		return nil, err
	}
	return items, nil
}
