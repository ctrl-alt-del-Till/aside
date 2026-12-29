package main

import (
	"context"
	"fmt"
)

// Mails in der Sprache des Kontos (users.locale), ohne Wahl Englisch wie die
// Anmeldeseite außerhalb deutscher Browser. Name: „aside“.

type mailText struct {
	Subject, Heading, Intro, Button, Footer, Plain string
}

// mailLocale liefert die Sprache eines Kontos ("de" oder "en").
func (a *App) mailLocale(ctx context.Context, uid string) string {
	var loc string
	_ = a.db.QueryRow(ctx, `SELECT locale FROM users WHERE id = $1`, uid).Scan(&loc)
	return normalizeLocale(loc)
}

func normalizeLocale(l string) string {
	if l == "de" {
		return "de"
	}
	return "en"
}

func welcomeMail(lang, username, url string) mailText {
	if lang == "de" {
		return mailText{
			Subject: "Willkommen bei aside – E-Mail-Adresse bestätigen",
			Heading: "Willkommen bei aside, " + username + "!",
			Intro:   "Dein Konto ist bereit. Bitte bestätige deine E-Mail-Adresse über den Knopf.",
			Button:  "E-Mail-Adresse bestätigen",
			Footer:  "Der Link ist 24 Stunden gültig. Hast du kein Konto angelegt, kannst du diese Mail ignorieren.",
			Plain:   fmt.Sprintf("Hallo %s,\n\nwillkommen bei aside! Bitte bestätige deine E-Mail-Adresse:\n%s\n\nDer Link ist 24 Stunden gültig.\n", username, url),
		}
	}
	return mailText{
		Subject: "Welcome to aside – confirm your email address",
		Heading: "Welcome to aside, " + username + "!",
		Intro:   "Your account is ready. Please confirm your email address with the button below.",
		Button:  "Confirm email address",
		Footer:  "This link expires in 24 hours. If you didn't create an account, you can ignore this email.",
		Plain:   fmt.Sprintf("Hi %s,\n\nWelcome to aside! Please confirm your email address:\n%s\n\nThis link expires in 24 hours.\n", username, url),
	}
}

func resetMail(lang, username, url string) mailText {
	if lang == "de" {
		return mailText{
			Subject: "aside – Passwort zurücksetzen",
			Heading: "Passwort zurücksetzen",
			Intro:   fmt.Sprintf("Hallo %s, über den Knopf wählst du ein neues Passwort für dein aside-Konto.", username),
			Button:  "Passwort zurücksetzen",
			Footer:  "Der Link ist 1 Stunde gültig. Hast du das nicht angefordert, kannst du diese Mail ignorieren.",
			Plain:   fmt.Sprintf("Hallo %s,\n\nwir haben eine Anfrage zum Zurücksetzen deines aside-Passworts erhalten. Öffne diesen Link innerhalb einer Stunde:\n%s\n\nHast du das nicht angefordert, kannst du diese Mail ignorieren.\n", username, url),
		}
	}
	return mailText{
		Subject: "aside – reset your password",
		Heading: "Reset your password",
		Intro:   fmt.Sprintf("Hi %s, use the button below to choose a new password for your aside account.", username),
		Button:  "Reset password",
		Footer:  "This link expires in 1 hour. If you didn't request this, you can ignore this email.",
		Plain:   fmt.Sprintf("Hi %s,\n\nWe received a request to reset your aside password. Open this link within 1 hour:\n%s\n\nIf you did not request this, you can ignore this email.\n", username, url),
	}
}

func emailChangeMail(lang, username, newEmail, url string) mailText {
	if lang == "de" {
		return mailText{
			Subject: "aside – neue E-Mail-Adresse bestätigen",
			Heading: "Neue E-Mail-Adresse bestätigen",
			Intro:   fmt.Sprintf("Hallo %s, bitte bestätige über den Knopf den Wechsel deiner aside-E-Mail-Adresse zu %s.", username, newEmail),
			Button:  "Neue Adresse bestätigen",
			Footer:  "Der Link ist 1 Stunde gültig. Hast du das nicht angefordert, ignoriere diese Mail; dein Konto bleibt unverändert.",
			Plain:   fmt.Sprintf("Hallo %s,\n\nbitte bestätige den Wechsel deiner aside-E-Mail-Adresse zu %s:\n%s\n\nDer Link ist 1 Stunde gültig.\n", username, newEmail, url),
		}
	}
	return mailText{
		Subject: "aside – confirm your new email address",
		Heading: "Confirm your new email address",
		Intro:   fmt.Sprintf("Hi %s, please confirm switching your aside email address to %s with the button below.", username, newEmail),
		Button:  "Confirm new address",
		Footer:  "This link expires in 1 hour. If you didn't request this change, ignore this email and your account won't change.",
		Plain:   fmt.Sprintf("Hi %s,\n\nPlease confirm changing your aside email address to %s:\n%s\n\nThis link expires in 1 hour.\n", username, newEmail, url),
	}
}

func (m mailText) html(url string) string {
	return renderBrandedEmail(m.Heading, m.Intro, m.Button, url, m.Footer)
}
