# Thunderbird ↔ Nextcloud Kontakt-Sync für Windows

Die mitgelieferte `KontaktSync.exe` prüft lokale Thunderbird-Adressbücher gegen ein Nextcloud-CardDAV-Adressbuch. Sie ist eine eigenständige Windows-Anwendung: **Python, Go, SQLite-Installation, Administratorrechte und weitere Programme sind auf dem Ziel-PC nicht erforderlich.**

## Downloads

- `KontaktSync.exe` für 64-Bit-Windows (x64)
- `KontaktSync-x86.exe` für 32-Bit-Windows (x86)
- `kontakt-sync.bat` als optionaler Starter, der automatisch die passende Exe auswählt
- Dieser `README.md` mit der Anleitung

Die Exe-Dateien können direkt aus dem Pull Request oder vom Branch heruntergeladen und lokal gestartet werden. Es ist keine Installation nötig. Die Exe ist nicht signiert; Windows SmartScreen kann beim ersten Start daher eine Warnung anzeigen.

## Voraussetzungen auf dem Ziel-PC

- Windows 10 oder Windows 11
- Thunderbird 102 oder neuer
- Nextcloud mit Contacts-App und CardDAV-Zugriff
- ein Nextcloud-App-Passwort mit Lese- und Schreibrecht für Contacts

Verwenden Sie nach Möglichkeit HTTPS und kein Hauptpasswort des Nextcloud-Kontos. Das App-Passwort wird nicht gespeichert und bei der interaktiven Eingabe nicht angezeigt.

## Start ohne Installation

1. Die Exe und optional den Batch-Starter in denselben Ordner herunterladen.
2. Thunderbird vollständig schließen. Andernfalls kann SQLite die Adressbuchdatei sperren.
3. `kontakt-sync.bat` per Doppelklick starten oder `KontaktSync.exe` direkt ausführen.
4. Im interaktiven Assistenten das Thunderbird-Adressbuch, die Nextcloud-URL, das Adressbuch, den Benutzernamen und das App-Passwort auswählen beziehungsweise eingeben.

Ohne Argumente startet das Programm den Assistenten. Standardmäßig wird nur geprüft; es werden keine Daten verändert.

Profile und Adressbücher können auch direkt angezeigt werden:

```bat
KontaktSync.exe --list-profiles
```

## Direkter Aufruf

Beispiel für das persönliche Thunderbird-Adressbuch:

```bat
KontaktSync.exe --database "%APPDATA%\Thunderbird\Profiles\DEIN-PROFIL\abook.sqlite" --server "https://cloud.example.com" --addressbook "Kontakte" --user "dein-benutzername"
```

`DEIN-PROFIL` durch den Ordner aus `--list-profiles` ersetzen. `--addressbook` kann entfallen, wenn es nur ein Nextcloud-Adressbuch gibt. Alternativ kann mit `--addressbook-url` die vollständige CardDAV-Adresse angegeben werden.

Der Batch-Starter akzeptiert dieselben Argumente:

```bat
kontakt-sync.bat --database "%APPDATA%\Thunderbird\Profiles\DEIN-PROFIL\abook.sqlite" --server "https://cloud.example.com"
```

Die Nextcloud-URL ist beispielsweise `https://cloud.example.com`. Das Programm ergänzt den CardDAV-Pfad `/remote.php/dav/` automatisch.

## Prüfung und Reparatur

### Nur prüfen

Ohne `--repair` werden keine Daten verändert:

```bat
KontaktSync.exe --database "%APPDATA%\Thunderbird\Profiles\DEIN-PROFIL\abook.sqlite" --server "https://cloud.example.com"
```

Der Bericht zeigt synchronisierte Kontakte, Kontakte nur auf einer Seite, unterschiedliche Contacts und UID-/E-Mail-Konflikte.

### Fehlende Kontakte auf Nextcloud hochladen

```bat
KontaktSync.exe --database "%APPDATA%\Thunderbird\Profiles\DEIN-PROFIL\abook.sqlite" --server "https://cloud.example.com" --repair
```

Vor der Ausführung wird um Bestätigung gebeten. Mit `--yes` kann diese Bestätigung in einem automatisierten Aufruf übersprungen werden.

Diese Reparatur:

- lädt nur Kontakte hoch, die auf Nextcloud fehlen
- löscht nichts
- überschreibt keine unterschiedlichen Kontakte
- exportiert nur auf Nextcloud vorhandene Kontakte nach `nextcloud-only.vcf`
- erstellt vor den Änderungen eine Sicherung

### Auch unterschiedliche Nextcloud-Kontakte überschreiben

```bat
KontaktSync.exe --database "%APPDATA%\Thunderbird\Profiles\DEIN-PROFIL\abook.sqlite" --server "https://cloud.example.com" --repair --update --yes
```

`--update` ist eine destruktive Option: Bei übereinstimmender UID wird die Nextcloud-Version mit der Thunderbird-Version überschrieben. Die Anfrage verwendet den bisherigen ETag, damit gleichzeitige Serveränderungen nicht unbemerkt überschrieben werden. Konflikte und Kontakte ohne verwertbaren ETag oder Server-URL werden übersprungen.

## Nach der Reparatur

1. Thunderbird öffnen und die Synchronisation des CardDAV-Adressbuchs auslösen.
2. Den erzeugten Bericht in `kontakt-sync-ergebnis\reparatur-bericht.txt` prüfen.
3. Falls Nextcloud-Kontakte nicht automatisch in Thunderbird importiert werden, `nextcloud-only.vcf` über die Thunderbird-Adressbuch-import-Funktion importieren.

Das Programm schreibt bewusst nicht direkt in die Thunderbird-SQLite-Datenbank. Nextcloud-Kontakte, die in Thunderbird fehlen, müssen von Thunderbird selbst synchronisiert oder manuell importiert werden.

## Sicherung und Ausgaben

Der Standard-Ausgabeordner ist `kontakt-sync-ergebnis` im aktuellen Arbeitsverzeichnis. Mit `--output` kann ein anderer Ordner gewählt werden.

Eine Reparatur erzeugt einen Zeitstempel-Ordner mit:

- `thunderbird-adressbuch.sqlite`
- `thunderbird/` und `nextcloud/` mit den vorherigen vCards
- `manifest.json`

Zusätzlich können `nextcloud-only.vcf` und `reparatur-bericht.txt` im Ausgabeordner liegen.

## Technische Grenzen

- Thunderbird speichert Kontakte seit Version 102 als vCard im Feld `_vCard`. Ältere Adressbücher ohne dieses Feld werden nicht ungeprüft konvertiert, sondern mit einem Hinweis abgelehnt.
- Der Vergleich ignoriert reine Formatierungsunterschiede sowie `VERSION`, `REV` und `PRODID`. Fachliche Unterschiede werden weiterhin gemeldet.
- Es werden keine Contacts gelöscht, damit eine einseitige Löschung nicht versehentlich propagiert wird.
- Bei mehreren möglichen E-Mail-Übereinstimmungen oder unterschiedlichen UIDs wird ein Konflikt gemeldet und nicht automatisch aufgelöst.

## Entwicklung und Tests

Die mitgelieferten Exe-Dateien sind bereits gebaut. Für die Entwicklung werden Go und die in `go.mod` festgelegten Module benötigt; für den normalen Gebrauch auf Windows ist das nicht erforderlich.

```bat
go test ./...
```

Die Tests verwenden temporäre SQLite-Datenbanken und einen lokalen CardDAV-Testserver. Sie benötigen keinen Nextcloud-Server und keine Administratorrechte.
