package main

import (
	"crypto/sha1"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

type manifestEntry struct {
	UID    string `json:"uid"`
	Source string `json:"source"`
	File   string `json:"file"`
}

type backupManifest struct {
	Created        string          `json:"created"`
	Database       string          `json:"database"`
	Thunderbird    []manifestEntry `json:"thunderbird"`
	Nextcloud      []manifestEntry `json:"nextcloud"`
	DatabaseBackup string          `json:"database_backup"`
}

func thunderbirdDataRoot() string {
	if appData := os.Getenv("APPDATA"); appData != "" {
		return filepath.Join(appData, "Thunderbird")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join("AppData", "Roaming", "Thunderbird")
	}
	return filepath.Join(home, "AppData", "Roaming", "Thunderbird")
}

func parseINISections(data string) map[string]map[string]string {
	sections := map[string]map[string]string{}
	current := ""
	for _, line := range strings.Split(normalizeNewlines(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, ";") || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			current = strings.TrimSpace(line[1 : len(line)-1])
			if sections[current] == nil {
				sections[current] = map[string]string{}
			}
			continue
		}
		if current == "" {
			continue
		}
		index := strings.Index(line, "=")
		if index < 0 {
			continue
		}
		key := strings.TrimSpace(line[:index])
		value := strings.TrimSpace(line[index+1:])
		sections[current][key] = value
	}
	return sections
}

func discoverProfiles() []string {
	root := thunderbirdDataRoot()
	profiles := map[string]bool{}
	if data, err := os.ReadFile(filepath.Join(root, "profiles.ini")); err == nil {
		for section, values := range parseINISections(string(data)) {
			if !strings.HasPrefix(section, "Profile") || values["Path"] == "" {
				continue
			}
			path := values["Path"]
			if values["IsRelative"] != "0" && !filepath.IsAbs(path) {
				path = filepath.Join(root, path)
			}
			if info, err := os.Stat(path); err == nil && info.IsDir() {
				absolute, err := filepath.Abs(path)
				if err == nil {
					profiles[absolute] = true
				}
			}
		}
	}
	profilesDir := filepath.Join(root, "Profiles")
	if entries, err := os.ReadDir(profilesDir); err == nil {
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			path := filepath.Join(profilesDir, entry.Name())
			if _, err := os.Stat(filepath.Join(path, "prefs.js")); err == nil {
				absolute, err := filepath.Abs(path)
				if err == nil {
					profiles[absolute] = true
				}
			}
		}
	}
	result := []string{}
	for profile := range profiles {
		result = append(result, profile)
	}
	sort.Strings(result)
	return result
}

func findAddressBooks(profile string) []string {
	databases := []string{}
	matches, _ := filepath.Glob(filepath.Join(profile, "abook*.sqlite"))
	databases = append(databases, matches...)
	history := filepath.Join(profile, "history.sqlite")
	if info, err := os.Stat(history); err == nil && !info.IsDir() {
		databases = append(databases, history)
	}
	sort.Strings(databases)
	return databases
}

func sqliteDSN(path string) (string, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	return "file:" + filepath.ToSlash(absolute) + "?mode=ro", nil
}

func readThunderbirdDatabase(path string) ([]Contact, error) {
	if info, err := os.Stat(path); err != nil || info.IsDir() {
		return nil, fmt.Errorf("Thunderbird-Datenbank nicht gefunden: %s", path)
	}
	dsn, err := sqliteDSN(path)
	if err != nil {
		return nil, err
	}
	database, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("Thunderbird-Datenbank konnte nicht geöffnet werden: %w", err)
	}
	defer database.Close()
	database.SetMaxOpenConns(1)
	if _, err := database.Exec("PRAGMA query_only = ON"); err != nil {
		return nil, fmt.Errorf("SQLite-Zugriff konnte nicht schreibgeschützt geöffnet werden: %w", err)
	}
	var propertyTables int
	if err := database.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='properties'").Scan(&propertyTables); err != nil {
		return nil, fmt.Errorf("Thunderbird-Datenbank konnte nicht gelesen werden: %w", err)
	}
	if propertyTables == 0 {
		return nil, fmt.Errorf("keine Thunderbird-Eigenschaftstabelle in %s gefunden", path)
	}
	rows, err := database.Query("SELECT card, value FROM properties WHERE name = '_vCard'")
	if err != nil {
		return nil, fmt.Errorf("Thunderbird-vCards konnten nicht gelesen werden: %w", err)
	}
	defer rows.Close()
	contacts := []Contact{}
	for rows.Next() {
		var card string
		var value string
		if err := rows.Scan(&card, &value); err != nil {
			return nil, err
		}
		contact, err := contactFromVCard(value, card, true)
		if err != nil {
			return nil, fmt.Errorf("Kontakt %s in %s ist ungültig: %w", card, path, err)
		}
		contacts = append(contacts, contact)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("Thunderbird-Datenbank konnte nicht gelesen werden: %w", err)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if len(contacts) == 0 {
		var count int
		if err := database.QueryRow("SELECT COUNT(*) FROM properties").Scan(&count); err != nil {
			return nil, err
		}
		if count > 0 {
			return nil, fmt.Errorf("dieses Adressbuch enthält keine vCards; Thunderbird 102 oder neuer wird benötigt")
		}
	}
	return contacts, nil
}

var unsafeFilenamePattern = regexp.MustCompile(`[^A-Za-z0-9_.-]+`)

func safeFilename(value string) string {
	value = unsafeFilenamePattern.ReplaceAllString(value, "_")
	value = strings.Trim(value, "._")
	if value == "" {
		return "kontakt"
	}
	if len(value) > 80 {
		value = value[:80]
	}
	return value
}

func writeContactBackup(directory, side string, contacts []Contact) ([]manifestEntry, error) {
	target := filepath.Join(directory, side)
	if err := os.MkdirAll(target, 0o755); err != nil {
		return nil, err
	}
	manifest := []manifestEntry{}
	for index, contact := range contacts {
		digest := fmt.Sprintf("%x", sha1.Sum([]byte(contact.SourceID)))[:8]
		name := safeFilename(contact.UID)
		if name == "kontakt" && contact.DisplayName != "" {
			name = safeFilename(contact.DisplayName)
		}
		filename := fmt.Sprintf("%04d-%s-%s.vcf", index+1, name, digest)
		path := filepath.Join(target, filename)
		if err := os.WriteFile(path, []byte(normalizeNewlines(contact.VCard)), 0o600); err != nil {
			return nil, err
		}
		manifest = append(manifest, manifestEntry{UID: contact.UID, Source: contact.SourceID, File: filepath.Join(side, filename)})
	}
	return manifest, nil
}

func uniqueBackupDirectory(output string) (string, error) {
	if err := os.MkdirAll(output, 0o755); err != nil {
		return "", err
	}
	stamp := time.Now().Format("20060102-150405")
	for counter := 1; ; counter++ {
		name := "backup-" + stamp
		if counter > 1 {
			name = fmt.Sprintf("backup-%s-%d", stamp, counter)
		}
		path := filepath.Join(output, name)
		if _, err := os.Stat(path); os.IsNotExist(err) {
			if err := os.Mkdir(path, 0o755); err != nil {
				return "", err
			}
			return path, nil
		} else if err != nil {
			return "", err
		}
	}
}

func createBackup(database string, localContacts, remoteContacts []Contact, output string) (string, error) {
	backup, err := uniqueBackupDirectory(output)
	if err != nil {
		return "", err
	}
	thunderbird, err := writeContactBackup(backup, "thunderbird", localContacts)
	if err != nil {
		return "", err
	}
	nextcloud, err := writeContactBackup(backup, "nextcloud", remoteContacts)
	if err != nil {
		return "", err
	}
	databaseData, err := os.ReadFile(database)
	if err != nil {
		return "", err
	}
	databaseBackup := filepath.Join(backup, "thunderbird-adressbuch.sqlite")
	if err := os.WriteFile(databaseBackup, databaseData, 0o600); err != nil {
		return "", err
	}
	manifest := backupManifest{
		Created:        time.Now().Format(time.RFC3339),
		Database:       database,
		Thunderbird:    thunderbird,
		Nextcloud:      nextcloud,
		DatabaseBackup: filepath.Base(databaseBackup),
	}
	encoded, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(backup, "manifest.json"), encoded, 0o600); err != nil {
		return "", err
	}
	return backup, nil
}

func writeRemoteOnlyFile(output string, matches []ContactMatch) (string, error) {
	content := []string{}
	for _, match := range matches {
		if match.Kind == "remote_only" && match.Remote != nil {
			content = append(content, strings.TrimRight(normalizeNewlines(match.Remote.VCard), "\n"))
		}
	}
	if len(content) == 0 {
		return "", nil
	}
	if err := os.MkdirAll(output, 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(output, "nextcloud-only.vcf")
	if err := os.WriteFile(path, []byte(strings.Join(content, "\n")+"\n"), 0o600); err != nil {
		return "", err
	}
	return path, nil
}
