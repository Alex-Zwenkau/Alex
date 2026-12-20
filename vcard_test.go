package main

import (
	"strings"
	"testing"
)

const testVCard = "BEGIN:VCARD\nVERSION:4.0\nUID:123\nFN:Max Mustermann\nEMAIL;PREF=1:max@example.com\nEND:VCARD\n"

func TestCanonicalizationIgnoresFormattingAndRevision(t *testing.T) {
	local := "BEGIN:VCARD\r\nVERSION:4.0\r\nUID:123\r\nFN:Max Mustermann\r\nEMAIL;PREF=1:max@example.com\r\nNOTE:Erste Zeile \r\n fortgesetzt\r\nREV:20260101T000000Z\r\nEND:VCARD\r\n"
	remote := "BEGIN:VCARD\nVERSION:3.0\nFN:Max Mustermann\nEMAIL;TYPE=INTERNET,PREF:max@example.com\nNOTE:Erste Zeile fortgesetzt\nUID:123\nPRODID:nextcloud\nREV:20260102T000000Z\nEND:VCARD\n"
	left, err := canonicalVCard(local)
	if err != nil {
		t.Fatal(err)
	}
	right, err := canonicalVCard(remote)
	if err != nil {
		t.Fatal(err)
	}
	if left != right {
		t.Fatalf("kanonische vCards unterscheiden sich:\n%s\n%s", left, right)
	}
}

func TestMissingUIDAndNameAreAdded(t *testing.T) {
	contact, err := contactFromVCard("BEGIN:VCARD\nVERSION:4.0\nEND:VCARD\n", "card-1", true)
	if err != nil {
		t.Fatal(err)
	}
	if contact.UID != "card-1" {
		t.Fatalf("UID = %q", contact.UID)
	}
	if !strings.Contains(contact.VCard, "UID:card-1") || !strings.Contains(contact.VCard, "FN:card-1") {
		t.Fatalf("vCard wurde nicht ergänzt: %s", contact.VCard)
	}
}

func TestInvalidVCardIsRejected(t *testing.T) {
	if _, err := contactFromVCard("BEGIN:VCARD\nFN:Ohne Ende\n", "card-1", false); err == nil {
		t.Fatal("erwarteter Fehler wurde nicht zurückgegeben")
	}
}

func testContact(t *testing.T, uid, email, name string) Contact {
	t.Helper()
	vcard := "BEGIN:VCARD\nVERSION:4.0\nUID:" + uid + "\nFN:" + name + "\nEMAIL:" + email + "\nEND:VCARD\n"
	contact, err := contactFromVCard(vcard, uid, false)
	if err != nil {
		t.Fatal(err)
	}
	return contact
}

func TestMatchingByUIDAndEmail(t *testing.T) {
	local := []Contact{
		testContact(t, "1", "one@example.com", "Eins"),
		testContact(t, "2", "two@example.com", "Zwei"),
	}
	remote := []Contact{
		testContact(t, "1", "one@example.com", "Eins"),
		testContact(t, "3", "three@example.com", "Drei"),
	}
	matches, err := matchContacts(local, remote)
	if err != nil {
		t.Fatal(err)
	}
	expected := []string{"synchronized", "local_only", "remote_only"}
	if len(matches) != len(expected) {
		t.Fatalf("Anzahl Matches = %d", len(matches))
	}
	for index, kind := range expected {
		if matches[index].Kind != kind {
			t.Errorf("Match %d = %s, erwartet %s", index, matches[index].Kind, kind)
		}
	}
}

func TestSameEmailWithDifferentUIDIsConflict(t *testing.T) {
	local := []Contact{testContact(t, "1", "same@example.com", "Eins")}
	remote := []Contact{testContact(t, "2", "same@example.com", "Zwei")}
	matches, err := matchContacts(local, remote)
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 1 || matches[0].Kind != "conflict" {
		t.Fatalf("Matches = %#v", matches)
	}
}

func TestDifferentContentIsReported(t *testing.T) {
	local := []Contact{testContact(t, "1", "one@example.com", "Alt")}
	remote := []Contact{testContact(t, "1", "one@example.com", "Neu")}
	matches, err := matchContacts(local, remote)
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 1 || matches[0].Kind != "different" {
		t.Fatalf("Matches = %#v", matches)
	}
}
