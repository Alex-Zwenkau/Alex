import sqlite3
import sys
import tempfile
import unittest
from pathlib import Path
from unittest.mock import Mock

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

import kontakt_sync as sync


VCARD = """BEGIN:VCARD
VERSION:4.0
UID:123
FN:Max Mustermann
EMAIL;PREF=1:max@example.com
END:VCARD
"""


class VCardTests(unittest.TestCase):
    def test_canonicalization_ignores_formatting_and_revision(self):
        local = (
            "BEGIN:VCARD\r\nVERSION:4.0\r\nUID:123\r\nFN:Max Mustermann\r\n"
            "EMAIL;PREF=1:max@example.com\r\nNOTE:Erste Zeile \r\n fortgesetzt\r\n"
            "REV:20260101T000000Z\r\nEND:VCARD\r\n"
        )
        remote = (
            "BEGIN:VCARD\nVERSION:3.0\nFN:Max Mustermann\n"
            "EMAIL;TYPE=INTERNET,PREF:max@example.com\nNOTE:Erste Zeile fortgesetzt\n"
            "UID:123\nPRODID:nextcloud\nREV:20260102T000000Z\nEND:VCARD\n"
        )
        self.assertEqual(sync.canonical_vcard(local), sync.canonical_vcard(remote))

    def test_missing_uid_and_name_are_added_for_thunderbird(self):
        contact = sync.contact_from_vcard(
            "BEGIN:VCARD\nVERSION:4.0\nEND:VCARD\n",
            "card-1",
            require_uid=True,
        )
        self.assertEqual(contact.uid, "card-1")
        self.assertIn("UID:card-1", contact.vcard)
        self.assertIn("FN:card-1", contact.vcard)

    def test_invalid_vcard_is_rejected(self):
        with self.assertRaises(sync.SyncError):
            sync.contact_from_vcard("BEGIN:VCARD\nFN:Ohne Ende\n", "card-1")


class ThunderbirdTests(unittest.TestCase):
    def test_reads_vcards_from_sqlite(self):
        with tempfile.TemporaryDirectory() as directory:
            database = Path(directory) / "abook.sqlite"
            connection = sqlite3.connect(database)
            connection.execute("CREATE TABLE properties (card TEXT, name TEXT, value TEXT)")
            connection.execute(
                "INSERT INTO properties (card, name, value) VALUES (?, ?, ?)",
                ("card-1", "_vCard", VCARD),
            )
            connection.commit()
            connection.close()
            contacts = sync.read_thunderbird_database(database)
            self.assertEqual(len(contacts), 1)
            self.assertEqual(contacts[0].uid, "123")
            self.assertEqual(contacts[0].emails, ["max@example.com"])

    def test_empty_address_book_is_supported(self):
        with tempfile.TemporaryDirectory() as directory:
            database = Path(directory) / "abook.sqlite"
            connection = sqlite3.connect(database)
            connection.execute("CREATE TABLE properties (card TEXT, name TEXT, value TEXT)")
            connection.close()
            self.assertEqual(sync.read_thunderbird_database(database), [])


class MatchingTests(unittest.TestCase):
    def contact(self, uid, email, name=None):
        return sync.contact_from_vcard(
            f"BEGIN:VCARD\nVERSION:4.0\nUID:{uid}\nFN:{name or uid}\nEMAIL:{email}\nEND:VCARD\n",
            uid,
        )

    def test_matching_by_uid_and_email(self):
        local = [self.contact("1", "one@example.com"), self.contact("2", "two@example.com")]
        remote = [self.contact("1", "one@example.com"), self.contact("3", "three@example.com")]
        matches = sync.match_contacts(local, remote)
        kinds = [match.kind for match in matches]
        self.assertEqual(kinds, ["synchronized", "local_only", "remote_only"])

    def test_same_email_with_different_uid_is_a_conflict(self):
        local = [self.contact("1", "same@example.com")]
        remote = [self.contact("2", "same@example.com")]
        matches = sync.match_contacts(local, remote)
        self.assertEqual(matches[0].kind, "conflict")

    def test_different_content_is_reported(self):
        local = [self.contact("1", "one@example.com", "Alt")]
        remote = [self.contact("1", "one@example.com", "Neu")]
        matches = sync.match_contacts(local, remote)
        self.assertEqual(matches[0].kind, "different")


class CardDAVTests(unittest.TestCase):
    def setUp(self):
        self.client = sync.CardDAVClient("https://cloud.example.com", "benutzer", "passwort")
        self.book = sync.AddressBook(
            "Kontakte",
            "https://cloud.example.com/remote.php/dav/addressbooks/users/benutzer/kontakte/",
        )

    def test_dav_root_is_normalized(self):
        self.assertEqual(
            self.client.dav_root,
            "https://cloud.example.com/remote.php/dav/",
        )
        self.assertEqual(
            sync.dav_root("https://cloud.example.com/remote.php/dav/addressbooks/users/benutzer/kontakte/"),
            "https://cloud.example.com/remote.php/dav/",
        )

    def test_report_response_is_parsed(self):
        body = f"""<?xml version="1.0"?>
        <d:multistatus xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:carddav">
          <d:response>
            <d:href>/remote.php/dav/addressbooks/users/benutzer/kontakte/123.vcf</d:href>
            <d:propstat>
              <d:prop>
                <d:getetag>"etag-1"</d:getetag>
                <c:address-data>{VCARD}</c:address-data>
              </d:prop>
              <d:status>HTTP/1.1 200 OK</d:status>
            </d:propstat>
          </d:response>
        </d:multistatus>
        """.encode("utf-8")
        contacts = self.client.parse_report(self.book, body)
        self.assertEqual(len(contacts), 1)
        self.assertEqual(contacts[0].uid, "123")
        self.assertEqual(contacts[0].etag, '"etag-1"')

    def test_new_contact_uses_if_none_match(self):
        self.client.request = Mock(return_value=(201, {}, b""))
        contact = sync.contact_from_vcard(VCARD, "123")
        self.client.put_contact(self.book, contact)
        args, kwargs = self.client.request.call_args
        self.assertEqual(args[0], "PUT")
        self.assertTrue(args[1].endswith("/123.vcf"))
        self.assertEqual(kwargs["headers"]["If-None-Match"], "*")

    def test_update_uses_etag_and_existing_href(self):
        self.client.request = Mock(return_value=(204, {}, b""))
        contact = sync.contact_from_vcard(VCARD, "123")
        self.client.put_contact(
            self.book,
            contact,
            etag='"etag-1"',
            href=self.book.url + "123.vcf",
        )
        args, kwargs = self.client.request.call_args
        self.assertEqual(kwargs["headers"]["If-Match"], '"etag-1"')
        self.assertNotIn("If-None-Match", kwargs["headers"])

    def test_update_requires_both_etag_and_href(self):
        contact = sync.contact_from_vcard(VCARD, "123")
        with self.assertRaises(sync.SyncError):
            self.client.put_contact(self.book, contact, etag='"etag-1"')

    def test_discovers_carddav_addressbooks(self):
        principal = b"""<d:multistatus xmlns:d="DAV:"><d:response><d:propstat><d:prop><d:current-user-principal><d:href>/remote.php/dav/principals/users/benutzer/</d:href></d:current-user-principal></d:prop></d:propstat></d:response></d:multistatus>"""
        home = b"""<d:multistatus xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:carddav"><d:response><d:propstat><d:prop><c:addressbook-home-set><d:href>/remote.php/dav/addressbooks/users/benutzer/</d:href></c:addressbook-home-set></d:prop></d:propstat></d:response></d:multistatus>"""
        listing = b"""<d:multistatus xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:carddav"><d:response><d:href>/remote.php/dav/addressbooks/users/benutzer/kontakte/</d:href><d:propstat><d:prop><d:resourcetype><d:collection/><c:addressbook/></d:resourcetype><d:displayname>Kontakte</d:displayname></d:prop></d:propstat></d:response></d:multistatus>"""
        responses = {
            "current-user-principal": principal,
            "addressbook-home-set": home,
            "addressbooks": listing,
        }
        self.client.propfind = Mock(side_effect=lambda url, name, depth="0": responses[name])
        books = self.client.discover_addressbooks()
        self.assertEqual(len(books), 1)
        self.assertEqual(books[0].name, "Kontakte")
        self.assertTrue(books[0].url.endswith("/kontakte/"))


if __name__ == "__main__":
    unittest.main()
