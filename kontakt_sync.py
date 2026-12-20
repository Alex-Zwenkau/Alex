import argparse
import base64
import configparser
import getpass
import hashlib
import json
import os
import re
import shutil
import sqlite3
import sys
import uuid
import xml.etree.ElementTree as ET
from dataclasses import dataclass
from datetime import datetime
from pathlib import Path
from typing import Dict, List, Optional, Sequence, Tuple
from urllib.error import HTTPError, URLError
from urllib.parse import quote, urljoin
from urllib.request import Request, urlopen

DAV_NS = "DAV:"
CARDDAV_NS = "urn:ietf:params:xml:ns:carddav"
NS = {"d": DAV_NS, "c": CARDDAV_NS}


class SyncError(Exception):
    def __init__(self, message: str, status: Optional[int] = None):
        super().__init__(message)
        self.status = status


@dataclass
class Contact:
    uid: str
    display_name: str
    emails: List[str]
    vcard: str
    source_id: str
    href: str = ""
    etag: str = ""


@dataclass
class AddressBook:
    name: str
    url: str


@dataclass
class ContactMatch:
    kind: str
    local: Optional[Contact]
    remote: Optional[Contact]
    reason: str = ""


def normalize_newlines(text: str) -> str:
    return text.replace("\r\n", "\n").replace("\r", "\n")


def unfold_vcard(text: str) -> List[str]:
    lines: List[str] = []
    for line in normalize_newlines(text).split("\n"):
        if line.startswith((" ", "\t")) and lines:
            lines[-1] += line[1:]
        elif line.strip():
            lines.append(line)
    return lines


def split_content_line(line: str) -> Tuple[str, str]:
    quoted = False
    escaped = False
    for index, char in enumerate(line):
        if escaped:
            escaped = False
            continue
        if char == "\\":
            escaped = True
            continue
        if char == '"':
            quoted = not quoted
            continue
        if char == ":" and not quoted:
            return line[:index], line[index + 1 :]
    return line, ""


def split_unquoted(text: str, delimiter: str) -> List[str]:
    parts: List[str] = []
    start = 0
    quoted = False
    escaped = False
    for index, char in enumerate(text):
        if escaped:
            escaped = False
            continue
        if char == "\\":
            escaped = True
            continue
        if char == '"':
            quoted = not quoted
            continue
        if char == delimiter and not quoted:
            parts.append(text[start:index])
            start = index + 1
    parts.append(text[start:])
    return parts


def decode_vcard_value(value: str) -> str:
    def replace(match: re.Match) -> str:
        char = match.group(1)
        return "\n" if char in ("n", "N") else char

    return re.sub(r"\\(.)", replace, value)


def escape_vcard_text(value: str) -> str:
    return (
        value.replace("\\", "\\\\")
        .replace("\n", "\\n")
        .replace(";", "\\;")
        .replace(",", "\\,")
    )


def parse_content_line(line: str) -> Tuple[str, Tuple[Tuple[str, str], ...], str]:
    left, value = split_content_line(line)
    segments = split_unquoted(left, ";")
    name = segments[0].upper()
    params: List[Tuple[str, str]] = []
    for segment in segments[1:]:
        if "=" in segment:
            key, param_value = segment.split("=", 1)
        else:
            key, param_value = segment, ""
        param_value = param_value.strip()
        if len(param_value) >= 2 and param_value[0] == '"' and param_value[-1] == '"':
            param_value = param_value[1:-1]
        params.append((key.upper(), param_value.upper()))
    return name, tuple(sorted(params)), value


def parse_vcard_properties(text: str) -> List[Tuple[str, Tuple[Tuple[str, str], ...], str]]:
    lines = unfold_vcard(text)
    begins = [index for index, line in enumerate(lines) if line.strip().upper() == "BEGIN:VCARD"]
    ends = [index for index, line in enumerate(lines) if line.strip().upper() == "END:VCARD"]
    if len(begins) != 1 or len(ends) != 1 or begins[0] >= ends[0]:
        raise SyncError("Ungültige vCard: BEGIN:VCARD und END:VCARD müssen genau einmal vorhanden sein.")
    properties: List[Tuple[str, Tuple[Tuple[str, str], ...], str]] = []
    for line in lines[begins[0] + 1 : ends[0]]:
        name, params, value = parse_content_line(line.lstrip())
        properties.append((name, params, decode_vcard_value(value)))
    return properties


def ensure_vcard_fields(text: str, uid: str, display_name: str) -> str:
    lines = unfold_vcard(text)
    if not lines or lines[0].strip().upper() != "BEGIN:VCARD":
        lines = ["BEGIN:VCARD"] + lines
    if not any(line.strip().upper() == "END:VCARD" for line in lines):
        lines.append("END:VCARD")
    begin = next(index for index, line in enumerate(lines) if line.strip().upper() == "BEGIN:VCARD")
    end = next(index for index, line in enumerate(lines) if line.strip().upper() == "END:VCARD")
    body = lines[begin + 1 : end]
    names = {parse_content_line(line.lstrip())[0] for line in body}
    if "VERSION" not in names:
        body.insert(0, "VERSION:4.0")
        names.add("VERSION")
    if "UID" not in names:
        body.insert(1 if "VERSION" in names else 0, f"UID:{uid}")
        names.add("UID")
    if "FN" not in names:
        position = 1 if body and body[0].upper().startswith("VERSION:") else 0
        if body and body[0].upper().startswith("VERSION:") and len(body) > 1 and body[1].upper().startswith("UID:"):
            position = 2
        body.insert(position, f"FN:{escape_vcard_text(display_name or uid)}")
    return "\n".join(lines[: begin + 1] + body + lines[end:]) + "\n"


def normalize_email_params(name: str, params: Tuple[Tuple[str, str], ...]) -> Tuple[Tuple[str, str], ...]:
    normalized: List[Tuple[str, str]] = []
    for key, value in params:
        if key == "TYPE":
            for item in value.split(","):
                if item == "PREF":
                    normalized.append(("PREF", "1"))
                elif name == "EMAIL" and item == "INTERNET":
                    continue
                else:
                    normalized.append(("TYPE", item))
        else:
            normalized.append((key, value))
    return tuple(sorted(set(normalized)))


def canonical_vcard(text: str) -> str:
    ignored = {"REV", "PRODID", "VERSION"}
    normalized: List[Tuple[str, Tuple[Tuple[str, str], ...], str]] = []
    for name, params, value in parse_vcard_properties(text):
        if name in ignored:
            continue
        normalized.append((name, normalize_email_params(name, params), value))
    return json.dumps(sorted(normalized), ensure_ascii=False)


def contact_from_vcard(vcard: str, source_id: str, require_uid: bool = False) -> Contact:
    properties = parse_vcard_properties(vcard)
    uids = [value for name, _, value in properties if name == "UID"]
    names = [value for name, _, value in properties if name == "FN"]
    emails = [value for name, _, value in properties if name == "EMAIL"]
    uid = uids[0] if uids else ""
    display_name = names[0] if names else ""
    if require_uid:
        uid = uid or source_id or str(uuid.uuid4())
        vcard = ensure_vcard_fields(vcard, uid, display_name or uid)
        properties = parse_vcard_properties(vcard)
        uids = [value for name, _, value in properties if name == "UID"]
        names = [value for name, _, value in properties if name == "FN"]
        emails = [value for name, _, value in properties if name == "EMAIL"]
        uid = uids[0]
        display_name = names[0] if names else uid
    return Contact(
        uid=uid,
        display_name=display_name or uid or source_id,
        emails=emails,
        vcard=vcard,
        source_id=source_id,
    )


def thunderbird_data_root() -> Path:
    app_data = os.environ.get("APPDATA")
    if app_data:
        return Path(app_data) / "Thunderbird"
    return Path.home() / "AppData" / "Roaming" / "Thunderbird"


def discover_profiles() -> List[Path]:
    root = thunderbird_data_root()
    profiles: List[Path] = []
    ini_path = root / "profiles.ini"
    if ini_path.is_file():
        parser = configparser.ConfigParser(strict=False)
        try:
            parser.read(ini_path, encoding="utf-8-sig")
            for section in parser.sections():
                if not section.startswith("Profile"):
                    continue
                raw_path = parser.get(section, "Path", fallback="").strip()
                if not raw_path:
                    continue
                relative = parser.get(section, "IsRelative", fallback="1").strip() == "1"
                path = root / raw_path if relative else Path(raw_path)
                if path.is_dir():
                    profiles.append(path.resolve())
        except (configparser.Error, OSError) as error:
            print(f"Hinweis: profiles.ini konnte nicht vollständig gelesen werden: {error}", file=sys.stderr)
    profiles_dir = root / "Profiles"
    if profiles_dir.is_dir():
        for path in profiles_dir.iterdir():
            if path.is_dir() and (path / "prefs.js").is_file():
                profiles.append(path.resolve())
    return sorted(set(profiles), key=lambda path: str(path).casefold())


def find_address_books(profile: Path) -> List[Path]:
    databases = sorted(profile.glob("abook*.sqlite"), key=lambda path: path.name.casefold())
    history = profile / "history.sqlite"
    if history.is_file():
        databases.append(history)
    return databases


def choose_path(paths: Sequence[Path], title: str) -> Path:
    if len(paths) == 1:
        return paths[0]
    print(title)
    for index, path in enumerate(paths, start=1):
        print(f"  {index}. {path}")
    while True:
        answer = input("Nummer eingeben: ").strip()
        if answer.isdigit() and 1 <= int(answer) <= len(paths):
            return paths[int(answer) - 1]
        print("Ungültige Nummer.")


def select_database(args: argparse.Namespace) -> Path:
    if args.database:
        path = args.database.expanduser().resolve()
        if not path.is_file():
            raise SyncError(f"Thunderbird-Datenbank nicht gefunden: {path}")
        return path
    profiles = [args.profile.expanduser().resolve()] if args.profile else discover_profiles()
    candidates: List[Path] = []
    for profile in profiles:
        candidates.extend(find_address_books(profile))
    candidates = sorted(set(candidates), key=lambda path: str(path).casefold())
    if not candidates:
        raise SyncError(
            "Keine Thunderbird-Adressbücher gefunden. Thunderbird muss installiert sein, oder --database muss explizit angegeben werden."
        )
    return choose_path(candidates, "Bitte das zu prüfende Thunderbird-Adressbuch auswählen:")


def read_thunderbird_database(path: Path) -> List[Contact]:
    if not path.is_file():
        raise SyncError(f"Datenbank nicht gefunden: {path}")
    try:
        connection = sqlite3.connect(path.resolve().as_uri() + "?mode=ro", uri=True)
        try:
            connection.execute("PRAGMA query_only = ON")
            tables = {row[0] for row in connection.execute("SELECT name FROM sqlite_master WHERE type='table'")}
            if "properties" not in tables:
                raise SyncError(f"Keine Thunderbird-Eigenschaftstabelle in {path} gefunden.")
            rows = connection.execute("SELECT card, value FROM properties WHERE name = '_vCard'").fetchall()
            if not rows:
                count = connection.execute("SELECT COUNT(*) FROM properties").fetchone()[0]
                if count:
                    raise SyncError(
                        "Dieses Adressbuch enthält keine vCards. Thunderbird 102 oder neuer wird benötigt."
                    )
                return []
            contacts: List[Contact] = []
            for card, value in rows:
                try:
                    contacts.append(contact_from_vcard(value or "", str(card), require_uid=True))
                except SyncError as error:
                    raise SyncError(f"Kontakt {card} in {path} ist ungültig: {error}") from error
            return contacts
        finally:
            connection.close()
    except sqlite3.Error as error:
        raise SyncError(
            f"Thunderbird-Datenbank konnte nicht gelesen werden: {path}\n"
            f"Thunderbird vollständig schließen und die Datei nicht sperren lassen. Technischer Fehler: {error}"
        ) from error


def dav_root(server: str) -> str:
    value = server.strip()
    if not value:
        raise SyncError("Nextcloud-URL darf nicht leer sein.")
    if not value.startswith(("https://", "http://")):
        value = "https://" + value
    parsed = value.rstrip("/")
    marker = "/remote.php/dav"
    if marker in parsed:
        parsed = parsed.split(marker, 1)[0] + marker
    else:
        parsed += marker
    return parsed + "/"


def absolute_url(base: str, href: str) -> str:
    return urljoin(base, href)


def xml_request_body(property_name: str) -> bytes:
    if property_name == "current-user-principal":
        prop = "<d:current-user-principal/>"
    elif property_name == "addressbook-home-set":
        prop = "<c:addressbook-home-set/>"
    elif property_name == "addressbooks":
        prop = "<d:resourcetype/><d:displayname/>"
    elif property_name == "card":
        prop = "<d:getetag/><d:resourcetype/>"
    else:
        raise ValueError(property_name)
    return (
        '<?xml version="1.0" encoding="utf-8"?>'
        f'<d:propfind xmlns:d="{DAV_NS}" xmlns:c="{CARDDAV_NS}"><d:prop>{prop}</d:prop></d:propfind>'
    ).encode("utf-8")


class CardDAVClient:
    def __init__(self, server: str, username: str, password: str, timeout: int = 30):
        self.server = server
        self.dav_root = dav_root(server)
        self.username = username
        self.password = password
        self.timeout = timeout
        token = base64.b64encode(f"{username}:{password}".encode("utf-8")).decode("ascii")
        self.authorization = "Basic " + token

    def request(
        self,
        method: str,
        url: str,
        data: Optional[bytes] = None,
        headers: Optional[Dict[str, str]] = None,
    ) -> Tuple[int, Dict[str, str], bytes]:
        request_headers = {
            "Authorization": self.authorization,
            "User-Agent": "Thunderbird-Nextcloud-KontaktSync/1.0",
            "Accept": "*/*",
        }
        if headers:
            request_headers.update(headers)
        request = Request(url, data=data, headers=request_headers, method=method)
        try:
            with urlopen(request, timeout=self.timeout) as response:
                response_headers = {key.lower(): value for key, value in response.headers.items()}
                return response.status, response_headers, response.read()
        except HTTPError as error:
            detail = error.read(1000).decode("utf-8", errors="replace").strip()
            if len(detail) > 500:
                detail = detail[:500] + "…"
            message = f"HTTP {error.code} bei {method} {url}"
            if detail:
                message += f": {detail}"
            raise SyncError(message, status=error.code) from error
        except URLError as error:
            raise SyncError(f"Netzwerkfehler bei {method} {url}: {error.reason}") from error

    def propfind(self, url: str, property_name: str, depth: str = "0") -> bytes:
        status, _, body = self.request(
            "PROPFIND",
            url,
            data=xml_request_body(property_name),
            headers={"Depth": depth, "Content-Type": "application/xml; charset=utf-8"},
        )
        if status not in (200, 207):
            raise SyncError(f"PROPFIND liefert unerwarteten Status {status}: {url}")
        return body

    def discover_addressbooks(self) -> List[AddressBook]:
        root = ET.fromstring(self.propfind(self.dav_root, "current-user-principal"))
        principal = root.find(".//d:current-user-principal/d:href", NS)
        if principal is None or not principal.text:
            raise SyncError("Nextcloud hat keinen aktuellen Benutzerprincipal zurückgegeben.")
        principal_url = absolute_url(self.dav_root, principal.text.strip())
        principal_root = ET.fromstring(self.propfind(principal_url, "addressbook-home-set"))
        home = principal_root.find(".//c:addressbook-home-set/d:href", NS)
        if home is None or not home.text:
            raise SyncError("Nextcloud hat keinen CardDAV-Adressbuch-Speicher zurückgegeben.")
        home_url = absolute_url(principal_url, home.text.strip())
        if not home_url.endswith("/"):
            home_url += "/"
        listing = ET.fromstring(self.propfind(home_url, "addressbooks", depth="1"))
        books: List[AddressBook] = []
        for response in listing.findall("d:response", NS):
            href = response.findtext("d:href", namespaces=NS)
            if not href:
                continue
            resource_types = response.findall(".//d:resourcetype/c:addressbook", NS)
            if not resource_types:
                continue
            name = response.findtext(".//d:displayname", namespaces=NS) or ""
            url = absolute_url(home_url, href.strip())
            if not url.endswith("/"):
                url += "/"
            books.append(AddressBook(name=name.strip() or url.rstrip("/").rsplit("/", 1)[-1], url=url))
        if not books:
            raise SyncError("Keine CardDAV-Adressbücher auf dem Nextcloud-Server gefunden.")
        return books

    def verify_addressbook(self, url: str) -> AddressBook:
        if not url.endswith("/"):
            url += "/"
        root = ET.fromstring(self.propfind(url, "addressbooks"))
        name = root.findtext(".//d:displayname", namespaces=NS) or "Kontakte"
        return AddressBook(name=name.strip(), url=url)

    def select_addressbook(self, addressbook_url: Optional[str], name: Optional[str]) -> AddressBook:
        if addressbook_url:
            return self.verify_addressbook(addressbook_url)
        books = self.discover_addressbooks()
        if name:
            matches = [
                book
                for book in books
                if book.name.casefold() == name.casefold() or book.url.casefold() == name.casefold()
            ]
            if not matches:
                available = ", ".join(book.name for book in books)
                raise SyncError(f"Adressbuch '{name}' nicht gefunden. Verfügbar: {available}")
            return matches[0]
        if len(books) == 1:
            return books[0]
        choices: List[AddressBook] = []
        print("Bitte das Nextcloud-Adressbuch auswählen:")
        for index, book in enumerate(books, start=1):
            print(f"  {index}. {book.name} ({book.url})")
            choices.append(book)
        while True:
            answer = input("Nummer eingeben: ").strip()
            if answer.isdigit() and 1 <= int(answer) <= len(choices):
                return choices[int(answer) - 1]
            print("Ungültige Nummer.")

    def report_all_contacts(self, book: AddressBook) -> bytes:
        body = (
            '<?xml version="1.0" encoding="utf-8"?>'
            f'<c:addressbook-query xmlns:d="{DAV_NS}" xmlns:c="{CARDDAV_NS}">'
            "<d:prop><d:getetag/><c:address-data/></d:prop>"
            '<c:filter><c:comp-filter name="VCARD"/></c:filter>'
            "</c:addressbook-query>"
        ).encode("utf-8")
        status, _, response_body = self.request(
            "REPORT",
            book.url,
            data=body,
            headers={"Depth": "1", "Content-Type": "application/xml; charset=utf-8"},
        )
        if status not in (200, 207):
            raise SyncError(f"CardDAV-REPORT liefert unerwarteten Status {status}: {book.url}")
        return response_body

    def parse_report(self, book: AddressBook, body: bytes) -> List[Contact]:
        root = ET.fromstring(body)
        contacts: List[Contact] = []
        missing_data: List[Tuple[str, str]] = []
        for response in root.findall("d:response", NS):
            href = response.findtext("d:href", namespaces=NS)
            if not href:
                continue
            url = absolute_url(book.url, href.strip())
            etag = ""
            vcard = ""
            for propstat in response.findall("d:propstat", NS):
                status = propstat.findtext("d:status", namespaces=NS) or ""
                if " 200 " not in f" {status} ":
                    continue
                prop = propstat.find("d:prop", NS)
                if prop is None:
                    continue
                etag = prop.findtext("d:getetag", namespaces=NS) or etag
                address_data = prop.find("c:address-data", NS)
                if address_data is not None:
                    vcard = "".join(address_data.itertext())
            if vcard.strip():
                contact = contact_from_vcard(vcard, source_id=url)
                contact.href = url
                contact.etag = etag
                contacts.append(contact)
            else:
                missing_data.append((url, etag))
        for url, etag in missing_data:
            contacts.append(self.get_contact(url, etag))
        return contacts

    def get_contact(self, url: str, etag: str = "") -> Contact:
        status, headers, body = self.request("GET", url, headers={"Accept": "text/vcard"})
        if status != 200:
            raise SyncError(f"GET liefert unerwarteten Status {status}: {url}")
        contact = contact_from_vcard(body.decode("utf-8-sig", errors="replace"), source_id=url)
        contact.href = url
        contact.etag = etag or headers.get("etag", "")
        return contact

    def fetch_contacts(self, book: AddressBook) -> List[Contact]:
        try:
            return self.parse_report(book, self.report_all_contacts(book))
        except SyncError as error:
            if error.status not in (400, 403, 404, 405, 501):
                raise
            return self.fetch_contacts_with_propfind(book)

    def fetch_contacts_with_propfind(self, book: AddressBook) -> List[Contact]:
        body = self.propfind(book.url, "card", depth="1")
        root = ET.fromstring(body)
        contacts: List[Contact] = []
        for response in root.findall("d:response", NS):
            href = response.findtext("d:href", namespaces=NS)
            if not href:
                continue
            if response.find(".//d:resourcetype/d:collection", NS) is not None:
                continue
            url = absolute_url(book.url, href.strip())
            etag = response.findtext(".//d:getetag", namespaces=NS) or ""
            contacts.append(self.get_contact(url, etag))
        return contacts

    def put_contact(
        self,
        book: AddressBook,
        contact: Contact,
        etag: str = "",
        href: str = "",
    ) -> None:
        if etag or href:
            if not etag or not href:
                raise SyncError("Für eine Aktualisierung werden ETag und Server-URL gemeinsam benötigt.")
            url = href
            headers = {"If-Match": etag}
        else:
            if not contact.uid:
                raise SyncError(f"Kontakt ohne UID kann nicht hochgeladen werden: {contact.source_id}")
            url = book.url + quote(contact.uid, safe="") + ".vcf"
            headers = {"If-None-Match": "*"}
        headers["Content-Type"] = "text/vcard; charset=utf-8"
        data = normalize_newlines(contact.vcard).replace("\n", "\r\n").encode("utf-8")
        status, _, _ = self.request("PUT", url, data=data, headers=headers)
        if status not in (200, 201, 204):
            raise SyncError(f"PUT liefert unerwarteten Status {status}: {url}")


def normalize_email(value: str) -> str:
    return value.strip().casefold()


def match_contacts(local_contacts: Sequence[Contact], remote_contacts: Sequence[Contact]) -> List[ContactMatch]:
    matches: List[ContactMatch] = []
    used_remote = set()
    remote_by_uid = {contact.uid: index for index, contact in enumerate(remote_contacts) if contact.uid}
    for local in local_contacts:
        remote_index = remote_by_uid.get(local.uid)
        reason = "UID"
        if remote_index in used_remote:
            matches.append(
                ContactMatch(
                    "conflict",
                    local,
                    remote_contacts[remote_index],
                    "Diese UID wurde bereits einem anderen Thunderbird-Kontakt zugeordnet.",
                )
            )
            continue
        if remote_index is None:
            local_emails = {normalize_email(email) for email in local.emails if normalize_email(email)}
            candidates = [
                index
                for index, remote in enumerate(remote_contacts)
                if index not in used_remote
                and local_emails
                & {normalize_email(email) for email in remote.emails if normalize_email(email)}
            ]
            if len(candidates) == 1:
                remote_index = candidates[0]
                reason = "E-Mail"
            elif len(candidates) > 1:
                matches.append(
                    ContactMatch("conflict", local, None, "Mehrdeutige E-Mail-Übereinstimmung auf Nextcloud.")
                )
                continue
        if remote_index is None:
            matches.append(ContactMatch("local_only", local, None))
            continue
        used_remote.add(remote_index)
        remote = remote_contacts[remote_index]
        if reason == "E-Mail" and local.uid != remote.uid:
            matches.append(
                ContactMatch(
                    "conflict",
                    local,
                    remote,
                    "Gleiche E-Mail, aber unterschiedliche UID; automatischer Abgleich übersprungen.",
                )
            )
        elif canonical_vcard(local.vcard) == canonical_vcard(remote.vcard):
            matches.append(ContactMatch("synchronized", local, remote, reason))
        else:
            matches.append(ContactMatch("different", local, remote, reason))
    for index, remote in enumerate(remote_contacts):
        if index not in used_remote:
            matches.append(ContactMatch("remote_only", None, remote))
    return matches


KIND_LABELS = {
    "synchronized": "Synchronisiert",
    "different": "Unterschiedlich",
    "local_only": "Nur in Thunderbird",
    "remote_only": "Nur in Nextcloud",
    "conflict": "Konflikt",
}


def contact_label(contact: Contact) -> str:
    name = contact.display_name or contact.uid or contact.source_id
    if contact.emails:
        return f"{name} <{', '.join(contact.emails)}>"
    return name


def format_report(matches: Sequence[ContactMatch]) -> str:
    counts = {kind: 0 for kind in KIND_LABELS}
    for match in matches:
        counts[match.kind] += 1
    lines = [
        f"Synchronisiert: {counts['synchronized']}",
        f"Nur in Thunderbird: {counts['local_only']}",
        f"Nur in Nextcloud: {counts['remote_only']}",
        f"Unterschiedlich: {counts['different']}",
        f"Konflikte: {counts['conflict']}",
        "",
    ]
    for match in matches:
        if match.kind == "synchronized":
            continue
        contact = match.local or match.remote
        if contact is None:
            continue
        lines.append(f"[{KIND_LABELS[match.kind]}] {contact_label(contact)}")
        if match.reason:
            lines.append(f"  Hinweis: {match.reason}")
    return "\n".join(lines).rstrip()


def print_report(matches: Sequence[ContactMatch]) -> None:
    print("\n" + format_report(matches) + "\n")


def safe_filename(value: str) -> str:
    cleaned = re.sub(r"[^A-Za-z0-9_.-]+", "_", value).strip("._")
    return (cleaned or "kontakt")[:80]


def unique_backup_directory(output: Path) -> Path:
    stamp = datetime.now().strftime("%Y%m%d-%H%M%S")
    base = output / f"backup-{stamp}"
    candidate = base
    counter = 2
    while candidate.exists():
        candidate = output / f"backup-{stamp}-{counter}"
        counter += 1
    candidate.mkdir(parents=True)
    return candidate


def write_contact_backup(directory: Path, side: str, contacts: Sequence[Contact]) -> List[Dict[str, str]]:
    target = directory / side
    target.mkdir(parents=True, exist_ok=True)
    manifest: List[Dict[str, str]] = []
    for index, contact in enumerate(contacts, start=1):
        digest = hashlib.sha1(contact.source_id.encode("utf-8")).hexdigest()[:8]
        filename = f"{index:04d}-{safe_filename(contact.uid or contact.display_name)}-{digest}.vcf"
        path = target / filename
        path.write_text(normalize_newlines(contact.vcard), encoding="utf-8")
        manifest.append(
            {
                "uid": contact.uid,
                "source": contact.source_id,
                "file": str(path.relative_to(directory)),
            }
        )
    return manifest


def create_backup(database: Path, local_contacts: Sequence[Contact], remote_contacts: Sequence[Contact], output: Path) -> Path:
    output.mkdir(parents=True, exist_ok=True)
    backup = unique_backup_directory(output)
    manifest = {
        "created": datetime.now().isoformat(timespec="seconds"),
        "database": str(database),
        "thunderbird": write_contact_backup(backup, "thunderbird", local_contacts),
        "nextcloud": write_contact_backup(backup, "nextcloud", remote_contacts),
    }
    database_backup = backup / "thunderbird-adressbuch.sqlite"
    shutil.copy2(database, database_backup)
    manifest["database_backup"] = database_backup.name
    (backup / "manifest.json").write_text(json.dumps(manifest, ensure_ascii=False, indent=2), encoding="utf-8")
    return backup


def write_remote_only_file(output: Path, matches: Sequence[ContactMatch]) -> Optional[Path]:
    remote_only = [match.remote for match in matches if match.kind == "remote_only" and match.remote is not None]
    if not remote_only:
        return None
    output.mkdir(parents=True, exist_ok=True)
    path = output / "nextcloud-only.vcf"
    content = "\n".join(normalize_newlines(contact.vcard).rstrip() for contact in remote_only if contact is not None)
    path.write_text(content + "\n", encoding="utf-8")
    return path


def repair_contacts(
    client: CardDAVClient,
    book: AddressBook,
    database: Path,
    local_contacts: Sequence[Contact],
    remote_contacts: Sequence[Contact],
    matches: Sequence[ContactMatch],
    update: bool,
    output: Path,
) -> int:
    backup = create_backup(database, local_contacts, remote_contacts, output)
    print(f"Sicherung erstellt: {backup}")
    errors: List[str] = []
    uploaded = 0
    updated = 0
    skipped = 0
    for match in matches:
        if match.kind == "local_only" and match.local is not None:
            try:
                client.put_contact(book, match.local)
                uploaded += 1
                print(f"Hochgeladen: {contact_label(match.local)}")
            except SyncError as error:
                errors.append(str(error))
                print(f"Fehler: {error}", file=sys.stderr)
        elif match.kind == "different" and match.local is not None and match.remote is not None and update:
            if match.reason != "UID" or not match.remote.etag or not match.remote.href:
                skipped += 1
                print(f"Übersprungen (Etag, Server-URL oder UID-Konflikt): {contact_label(match.local)}")
                continue
            try:
                client.put_contact(book, match.local, etag=match.remote.etag, href=match.remote.href)
                updated += 1
                print(f"Aktualisiert: {contact_label(match.local)}")
            except SyncError as error:
                errors.append(str(error))
                print(f"Fehler: {error}", file=sys.stderr)
        elif match.kind == "conflict":
            skipped += 1
    remote_only_path = write_remote_only_file(output, matches)
    if remote_only_path:
        print(f"Nur auf Nextcloud vorhanden, zur manuellen Verwendung exportiert: {remote_only_path}")
    print(f"Hochgeladen: {uploaded}; aktualisiert: {updated}; übersprungen: {skipped}")
    print("Nextcloud wird zur Kontrolle erneut gelesen …")
    try:
        remote_after = client.fetch_contacts(book)
        matches_after = match_contacts(local_contacts, remote_after)
        print_report(matches_after)
        output.mkdir(parents=True, exist_ok=True)
        report_path = output / "reparatur-bericht.txt"
        report_path.write_text(format_report(matches_after) + "\n", encoding="utf-8")
        print(f"Bericht gespeichert: {report_path}")
    except SyncError as error:
        errors.append(f"Kontrollabgleich fehlgeschlagen: {error}")
    if errors:
        print("\nEin oder mehrere Schritte sind fehlgeschlagen:", file=sys.stderr)
        for error in errors:
            print(f"- {error}", file=sys.stderr)
        return 1
    print("\nThunderbird jetzt öffnen und die Synchronisation auslösen.")
    if remote_only_path:
        print("Falls Nextcloud-Kontakte nicht automatisch importiert werden, nextcloud-only.vcf in Thunderbird importieren.")
    return 0


def list_profiles() -> None:
    profiles = discover_profiles()
    if not profiles:
        print(f"Keine Thunderbird-Profile unter {thunderbird_data_root()} gefunden.")
        return
    for profile in profiles:
        print(profile)
        databases = find_address_books(profile)
        if databases:
            for database in databases:
                print(f"  {database}")
        else:
            print("  Keine abook*.sqlite-/history.sqlite-Dateien gefunden.")


def build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(
        description="Prüft und repariert Thunderbird-/Nextcloud-Kontakte über CardDAV. Standard ist eine reine Prüfung."
    )
    parser.add_argument("--database", type=Path, help="Pfad zu abook.sqlite, abook-1.sqlite oder history.sqlite")
    parser.add_argument("--profile", type=Path, help="Thunderbird-Profilordner")
    parser.add_argument("--list-profiles", action="store_true", help="Gefundene Thunderbird-Profile und Adressbücher anzeigen")
    parser.add_argument("--server", help="Nextcloud-URL, zum Beispiel https://cloud.example.com")
    parser.add_argument("--addressbook-url", help="Vollständige CardDAV-Adresse eines Adressbuchs")
    parser.add_argument("--addressbook", help="Name des Nextcloud-Adressbuchs")
    parser.add_argument("--user", help="Nextcloud-Benutzername")
    parser.add_argument("--repair", action="store_true", help="Fehlende Thunderbird-Kontakte auf Nextcloud hochladen")
    parser.add_argument("--update", action="store_true", help="Unterschiedliche Nextcloud-Kontakte mit Thunderbird überschreiben")
    parser.add_argument("--yes", action="store_true", help="Reparaturbestätigung nicht interaktiv anzeigen")
    parser.add_argument("--output", type=Path, help="Zielordner für Sicherungen und Berichte")
    return parser


def main(argv: Optional[Sequence[str]] = None) -> int:
    parser = build_parser()
    args = parser.parse_args(argv)
    if args.list_profiles:
        list_profiles()
        return 0
    if args.update and not args.repair:
        parser.error("--update benötigt --repair.")
    try:
        database = select_database(args)
        local_contacts = read_thunderbird_database(database)
        print(f"Thunderbird-Adressbuch: {database}")
        print(f"Thunderbird-Kontakte gelesen: {len(local_contacts)}")
        server = args.server or args.addressbook_url
        if not server:
            server = input("Nextcloud-URL (z. B. https://cloud.example.com): ").strip()
        username = args.user or input("Nextcloud-Benutzername: ").strip()
        if not username:
            raise SyncError("Nextcloud-Benutzername darf nicht leer sein.")
        password = getpass.getpass("Nextcloud-App-Passwort (Eingabe bleibt verborgen): ")
        if not password:
            raise SyncError("Nextcloud-App-Passwort darf nicht leer sein.")
        client = CardDAVClient(server, username, password)
        book = client.select_addressbook(args.addressbook_url, args.addressbook)
        print(f"Nextcloud-Adressbuch: {book.name} ({book.url})")
        remote_contacts = client.fetch_contacts(book)
        print(f"Nextcloud-Kontakte gelesen: {len(remote_contacts)}")
        matches = match_contacts(local_contacts, remote_contacts)
        print_report(matches)
        if not args.repair:
            print("Reine Prüfung abgeschlossen; keine Daten verändert.")
            return 0
        planned_uploads = sum(match.kind == "local_only" for match in matches)
        planned_updates = sum(match.kind == "different" for match in matches) if args.update else 0
        print(f"Geplante Änderungen: {planned_uploads} neue Contacts, {planned_updates} aktualisierte Contacts.")
        print("Es werden keine Contacts gelöscht.")
        if not args.yes:
            answer = input("Reparatur jetzt ausführen? [j/N]: ").strip().casefold()
            if answer not in ("j", "ja", "y", "yes"):
                print("Abgebrochen; keine Daten verändert.")
                return 0
        output = args.output or Path.cwd() / "kontakt-sync-ergebnis"
        return repair_contacts(
            client,
            book,
            database,
            local_contacts,
            remote_contacts,
            matches,
            args.update,
            output.expanduser().resolve(),
        )
    except (SyncError, OSError, ET.ParseError) as error:
        print(f"Fehler: {error}", file=sys.stderr)
        return 1
    except KeyboardInterrupt:
        print("\nAbgebrochen.", file=sys.stderr)
        return 1


if __name__ == "__main__":
    sys.exit(main())
