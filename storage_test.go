package main

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

func createTestDatabase(t *testing.T, withContact bool) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "abook.sqlite")
	database, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if _, err := database.Exec("CREATE TABLE properties (card TEXT, name TEXT, value TEXT)"); err != nil {
		t.Fatal(err)
	}
	if withContact {
		if _, err := database.Exec("INSERT INTO properties (card, name, value) VALUES (?, ?, ?)", "card-1", "_vCard", testVCard); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

func TestReadsVCardsFromSQLite(t *testing.T) {
	path := createTestDatabase(t, true)
	contacts, err := readThunderbirdDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(contacts) != 1 || contacts[0].UID != "123" {
		t.Fatalf("Kontakte = %#v", contacts)
	}
	if len(contacts[0].Emails) != 1 || contacts[0].Emails[0] != "max@example.com" {
		t.Fatalf("E-Mails = %#v", contacts[0].Emails)
	}
}

func TestEmptyAddressBookIsSupported(t *testing.T) {
	path := createTestDatabase(t, false)
	contacts, err := readThunderbirdDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(contacts) != 0 {
		t.Fatalf("Kontakte = %#v", contacts)
	}
}

func TestBackupContainsDatabaseAndVCards(t *testing.T) {
	path := createTestDatabase(t, true)
	contacts, err := readThunderbirdDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	output := t.TempDir()
	backup, err := createBackup(path, contacts, contacts, output)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"thunderbird-adressbuch.sqlite", "manifest.json", "thunderbird", "nextcloud"} {
		if _, err := os.Stat(filepath.Join(backup, name)); err != nil {
			t.Errorf("%s fehlt: %v", name, err)
		}
	}
}
