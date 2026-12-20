# Thunderbird ↔ Nextcloud Kontakt-Sync für Windows

`kontakt_sync.py` prüft lokale Thunderbird-Adressbücher gegen ein Nextcloud-CardDAV-Adressbuch. Das Skript benötigt keine zusätzlichen Python-Pakete.

## Was das Skript kann

- Thunderbird-Profile und Adressbücher unter Windows finden
- vCards aus `abook.sqlite`, `abook-1.sqlite`, weiteren `abook*.sqlite`-Dateien und `history.sqlite` lesen
- Nextcloud-Adressbücher über CardDAV ermitteln und Kontakte vergleichen
- einen reinen Prüflauf ohne Änderungen durchführen
- auf Nextcloud fehlende Thunderbird-Kontakte hochladen
- unterschiedliche Contacts und Konflikte zunächst nur melden
- nur auf Nextcloud vorhandene Kontakte als `nextcloud-only.vcf` exportieren
- vor einer Reparatur eine Sicherung mit SQLite-Datei, vCards und Manifest erstellen
- nach einer Reparatur den Server erneut lesen und einen Bericht speichern

## Voraussetzungen

- Windows 10 oder Windows 11
- Python 3.9 oder neuer, zum Beispiel von [python.org](https://www.python.org/downloads/)
- Thunderbird 102 oder neuer
- Nextcloud mit Contacts-App und CardDAV-Zugriff
- ein Nextcloud-App-Passwort mit Lese- und Schreibrecht für Contacts

Das App-Passwort wird nicht gespeichert und bei der Eingabe nicht angezeigt. Verwende nach Möglichkeit HTTPS und kein Hauptpasswort deines Nextcloud-Kontos.

## Start in PowerShell

1. `kontakt_sync.py` lokal speichern.
2. Thunderbird vollständig schließen. Andernfalls kann SQLite die Adressbuchdatei sperren.
3. PowerShell im Ordner mit dem Skript öffnen.
4. Vorhandene Profile anzeigen:

```powershell
py -3 kontakt_sync.py --list-profiles
```

5. Den Assistenten interaktiv starten:

```powershell
py -3 kontakt_sync.py
```

Alternativ kann `kontakt-sync.bat` per Doppelklick gestartet werden. Der Starter akzeptiert dieselben Argumente wie das Python-Skript.

Das Skript fragt bei mehreren Dateien oder Adressbüchern nach der Auswahl. Anschließend werden Nextcloud-URL, Benutzername und App-Passwort abgefragt. Standardmäßig findet nur die Prüfung statt.

## Direkter Aufruf

Beispiel für das persönliche Thunderbird-Adressbuch:

```powershell
py -3 kontakt_sync.py `
  --database "$env:APPDATA\Thunderbird\Profiles\DEIN-PROFIL\abook.sqlite" `
  --server "https://cloud.example.com" `
  --addressbook "Kontakte" `
  --user "dein-benutzername"
```

`DEIN-PROFIL` durch den Ordner aus `--list-profiles` ersetzen. `--addressbook` kann entfallen, wenn es nur ein Nextcloud-Adressbuch gibt. Alternativ kann mit `--addressbook-url` die vollständige CardDAV-Adresse eines Adressbuchs angegeben werden.

Die Nextcloud-URL ist beispielsweise `https://cloud.example.com`. Das Skript ergänzt den CardDAV-Pfad `/remote.php/dav/` automatisch.

## Prüfung und Reparatur

### Nur prüfen

Ohne `--repair` werden keine Daten verändert:

```powershell
py -3 kontakt_sync.py --database "$env:APPDATA\Thunderbird\Profiles\DEIN-PROFIL\abook.sqlite" --server "https://cloud.example.com"
```

Der Bericht zeigt:

- synchronisierte Kontakte
- nur in Thunderbird vorhandene Kontakte
- nur in Nextcloud vorhandene Kontakte
- unterschiedliche Kontakte
- Konflikte, etwa gleiche E-Mail-Adresse mit unterschiedlichen UIDs

### Fehlende Kontakte auf Nextcloud hochladen

```powershell
py -3 kontakt_sync.py --database "$env:APPDATA\Thunderbird\Profiles\DEIN-PROFIL\abook.sqlite" --server "https://cloud.example.com" --repair
```

Vor der Ausführung wird um Bestätigung gebeten. Mit `--yes` kann die Bestätigung in einem automatisierten Aufruf übersprungen werden.

Diese Reparatur:

- lädt nur Kontakte hoch, die auf Nextcloud fehlen
- löscht nichts
- überschreibt keine unterschiedlichen Kontakte
- exportiert nur auf Nextcloud vorhandene Kontakte nach `nextcloud-only.vcf`
- erstellt vor den Änderungen eine Sicherung

### Auch unterschiedliche Nextcloud-Kontakte überschreiben

```powershell
py -3 kontakt_sync.py --database "$env:APPDATA\Thunderbird\Profiles\DEIN-PROFIL\abook.sqlite" --server "https://cloud.example.com" --repair --update --yes
```

`--update` ist eine destruktive Option: Bei übereinstimmender UID wird die Nextcloud-Version mit der Thunderbird-Version überschrieben. Die Anfrage verwendet den bisherigen ETag, damit gleichzeitige Serveränderungen nicht unbemerkt überschrieben werden. Konflikte und Kontakte ohne verwertbaren ETag werden übersprungen.

## Nach der Reparatur

1. Thunderbird öffnen und die Synchronisation des CardDAV-Adressbuchs auslösen.
2. Den erzeugten Bericht in `kontakt-sync-ergebnis\reparatur-bericht.txt` prüfen.
3. Falls Nextcloud-Kontakte nicht automatisch in Thunderbird importiert werden, `nextcloud-only.vcf` über die Thunderbird-Adressbuch-import-Funktion importieren.

Das Skript schreibt bewusst nicht direkt in die Thunderbird-SQLite-Datenbank. So werden keine Thunderbird-interna oder gleichzeitige Änderungen beschädigt. Nextcloud-Kontakte, die in Thunderbird fehlen, müssen von Thunderbird selbst synchronisiert oder manuell importiert werden.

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

## Tests

```powershell
py -3 -m unittest discover -s tests -v
```

Die Tests verwenden temporäre SQLite-Datenbanken und gemockte CardDAV-Antworten; sie benötigen keinen Nextcloud-Server.
