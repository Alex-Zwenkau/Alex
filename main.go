package main

import (
	"bufio"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/term"
)

var inputReader = bufio.NewReader(os.Stdin)

func prompt(text string) (string, error) {
	fmt.Print(text)
	line, err := inputReader.ReadString('\n')
	if err != nil && len(line) == 0 {
		return "", err
	}
	return strings.TrimSpace(line), nil
}

func promptPassword(text string) (string, error) {
	fmt.Print(text)
	if term.IsTerminal(int(os.Stdin.Fd())) {
		value, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Println()
		return string(value), err
	}
	return prompt("")
}

func chooseIndex(labels []string, title string) (int, error) {
	if len(labels) == 1 {
		return 0, nil
	}
	fmt.Println(title)
	for index, label := range labels {
		fmt.Printf("  %d. %s\n", index+1, label)
	}
	for {
		answer, err := prompt("Nummer eingeben: ")
		if err != nil {
			return -1, err
		}
		number, err := strconv.Atoi(answer)
		if err == nil && number >= 1 && number <= len(labels) {
			return number - 1, nil
		}
		fmt.Println("Ungültige Nummer.")
	}
}

func selectDatabase(databasePath, profilePath string) (string, error) {
	if databasePath != "" {
		absolute, err := filepath.Abs(databasePath)
		if err != nil {
			return "", err
		}
		if info, err := os.Stat(absolute); err != nil || info.IsDir() {
			return "", fmt.Errorf("Thunderbird-Datenbank nicht gefunden: %s", absolute)
		}
		return absolute, nil
	}
	profiles := []string{}
	if profilePath != "" {
		absolute, err := filepath.Abs(profilePath)
		if err != nil {
			return "", err
		}
		profiles = append(profiles, absolute)
	} else {
		profiles = discoverProfiles()
	}
	candidates := []string{}
	seen := map[string]bool{}
	for _, profile := range profiles {
		for _, database := range findAddressBooks(profile) {
			if !seen[database] {
				seen[database] = true
				candidates = append(candidates, database)
			}
		}
	}
	sort.Strings(candidates)
	if len(candidates) == 0 {
		return "", fmt.Errorf("keine Thunderbird-Adressbücher gefunden; --database muss explizit angegeben werden")
	}
	labels := make([]string, len(candidates))
	copy(labels, candidates)
	index, err := chooseIndex(labels, "Bitte das zu prüfende Thunderbird-Adressbuch auswählen:")
	if err != nil {
		return "", err
	}
	return candidates[index], nil
}

func selectAddressBook(client *CardDAVClient, addressBookURL, name string) (AddressBook, error) {
	if addressBookURL != "" {
		return client.VerifyAddressBook(addressBookURL)
	}
	books, err := client.DiscoverAddressBooks()
	if err != nil {
		return AddressBook{}, err
	}
	if name != "" {
		for _, book := range books {
			if strings.EqualFold(book.Name, name) || strings.EqualFold(book.URL, name) {
				return book, nil
			}
		}
		available := []string{}
		for _, book := range books {
			available = append(available, book.Name)
		}
		return AddressBook{}, fmt.Errorf("Adressbuch '%s' nicht gefunden; verfügbar: %s", name, strings.Join(available, ", "))
	}
	labels := make([]string, len(books))
	for index, book := range books {
		labels[index] = fmt.Sprintf("%s (%s)", book.Name, book.URL)
	}
	index, err := chooseIndex(labels, "Bitte das Nextcloud-Adressbuch auswählen:")
	if err != nil {
		return AddressBook{}, err
	}
	return books[index], nil
}

func listProfiles() {
	profiles := discoverProfiles()
	if len(profiles) == 0 {
		fmt.Printf("Keine Thunderbird-Profile unter %s gefunden.\n", thunderbirdDataRoot())
		return
	}
	for _, profile := range profiles {
		fmt.Println(profile)
		databases := findAddressBooks(profile)
		if len(databases) == 0 {
			fmt.Println("  Keine abook*.sqlite-/history.sqlite-Dateien gefunden.")
		}
		for _, database := range databases {
			fmt.Printf("  %s\n", database)
		}
	}
}

func repairContacts(client *CardDAVClient, book AddressBook, database string, localContacts, remoteContacts []Contact, matches []ContactMatch, update bool, output string) int {
	backup, err := createBackup(database, localContacts, remoteContacts, output)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Fehler bei der Sicherung:", err)
		return 1
	}
	fmt.Println("Sicherung erstellt:", backup)
	errorsFound := []string{}
	uploaded := 0
	updated := 0
	skipped := 0
	for _, match := range matches {
		switch {
		case match.Kind == "local_only" && match.Local != nil:
			if err := client.PutContact(book, *match.Local, "", ""); err != nil {
				errorsFound = append(errorsFound, err.Error())
				fmt.Fprintln(os.Stderr, "Fehler:", err)
			} else {
				uploaded++
				fmt.Println("Hochgeladen:", contactLabel(match.Local))
			}
		case match.Kind == "different" && match.Local != nil && match.Remote != nil && update:
			if match.Reason != "UID" || match.Remote.ETag == "" || match.Remote.Href == "" {
				skipped++
				fmt.Println("Übersprungen (ETag, Server-URL oder UID-Konflikt):", contactLabel(match.Local))
				continue
			}
			if err := client.PutContact(book, *match.Local, match.Remote.ETag, match.Remote.Href); err != nil {
				errorsFound = append(errorsFound, err.Error())
				fmt.Fprintln(os.Stderr, "Fehler:", err)
			} else {
				updated++
				fmt.Println("Aktualisiert:", contactLabel(match.Local))
			}
		case match.Kind == "conflict":
			skipped++
		}
	}
	remoteOnlyPath, err := writeRemoteOnlyFile(output, matches)
	if err != nil {
		errorsFound = append(errorsFound, err.Error())
	} else if remoteOnlyPath != "" {
		fmt.Println("Nur auf Nextcloud vorhanden, exportiert:", remoteOnlyPath)
	}
	fmt.Printf("Hochgeladen: %d; aktualisiert: %d; übersprungen: %d\n", uploaded, updated, skipped)
	fmt.Println("Nextcloud wird zur Kontrolle erneut gelesen …")
	remoteAfter, err := client.FetchContacts(book)
	if err != nil {
		errorsFound = append(errorsFound, "Kontrollabgleich fehlgeschlagen: "+err.Error())
	} else {
		matchesAfter, err := matchContacts(localContacts, remoteAfter)
		if err != nil {
			errorsFound = append(errorsFound, err.Error())
		} else {
			fmt.Println("\n" + formatReport(matchesAfter) + "\n")
			if err := os.MkdirAll(output, 0o755); err != nil {
				errorsFound = append(errorsFound, err.Error())
			} else {
				reportPath := filepath.Join(output, "reparatur-bericht.txt")
				if err := os.WriteFile(reportPath, []byte(formatReport(matchesAfter)+"\n"), 0o600); err != nil {
					errorsFound = append(errorsFound, err.Error())
				} else {
					fmt.Println("Bericht gespeichert:", reportPath)
				}
			}
		}
	}
	if len(errorsFound) > 0 {
		fmt.Fprintln(os.Stderr, "\nEin oder mehrere Schritte sind fehlgeschlagen:")
		for _, message := range errorsFound {
			fmt.Fprintln(os.Stderr, "-", message)
		}
		return 1
	}
	fmt.Println("\nThunderbird jetzt öffnen und die Synchronisation auslösen.")
	if remoteOnlyPath != "" {
		fmt.Println("Falls Nextcloud-Kontakte nicht automatisch importiert werden, nextcloud-only.vcf in Thunderbird importieren.")
	}
	return 0
}

func run() int {
	databasePath := flag.String("database", "", "Pfad zu abook.sqlite, abook-1.sqlite oder history.sqlite")
	profilePath := flag.String("profile", "", "Thunderbird-Profilordner")
	listProfileFlag := flag.Bool("list-profiles", false, "Gefundene Thunderbird-Profile anzeigen")
	server := flag.String("server", "", "Nextcloud-URL, zum Beispiel https://cloud.example.com")
	addressBookURL := flag.String("addressbook-url", "", "Vollständige CardDAV-Adresse eines Adressbuchs")
	addressBookName := flag.String("addressbook", "", "Name des Nextcloud-Adressbuchs")
	username := flag.String("user", "", "Nextcloud-Benutzername")
	repair := flag.Bool("repair", false, "Fehlende Thunderbird-Kontakte auf Nextcloud hochladen")
	update := flag.Bool("update", false, "Unterschiedliche Nextcloud-Kontakte überschreiben")
	yes := flag.Bool("yes", false, "Reparaturbestätigung überspringen")
	output := flag.String("output", "", "Zielordner für Sicherungen und Berichte")
	flag.Parse()
	if *listProfileFlag {
		listProfiles()
		return 0
	}
	if *update && !*repair {
		fmt.Fprintln(os.Stderr, "--update benötigt --repair.")
		return 2
	}
	database, err := selectDatabase(*databasePath, *profilePath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Fehler:", err)
		return 1
	}
	localContacts, err := readThunderbirdDatabase(database)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Fehler:", err)
		return 1
	}
	fmt.Println("Thunderbird-Adressbuch:", database)
	fmt.Println("Thunderbird-Kontakte gelesen:", len(localContacts))
	serverURL := *server
	if serverURL == "" {
		serverURL = *addressBookURL
	}
	if serverURL == "" {
		serverURL, err = prompt("Nextcloud-URL (z. B. https://cloud.example.com): ")
		if err != nil {
			fmt.Fprintln(os.Stderr, "Fehler:", err)
			return 1
		}
	}
	user := *username
	if user == "" {
		user, err = prompt("Nextcloud-Benutzername: ")
		if err != nil || user == "" {
			fmt.Fprintln(os.Stderr, "Fehler: Nextcloud-Benutzername darf nicht leer sein")
			return 1
		}
	}
	password, err := promptPassword("Nextcloud-App-Passwort (Eingabe bleibt verborgen): ")
	if err != nil || password == "" {
		fmt.Fprintln(os.Stderr, "Fehler: Nextcloud-App-Passwort darf nicht leer sein")
		return 1
	}
	client, err := NewCardDAVClient(serverURL, user, password)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Fehler:", err)
		return 1
	}
	book, err := selectAddressBook(client, *addressBookURL, *addressBookName)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Fehler:", err)
		return 1
	}
	fmt.Println("Nextcloud-Adressbuch:", book.Name, "(", book.URL, ")")
	remoteContacts, err := client.FetchContacts(book)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Fehler:", err)
		return 1
	}
	fmt.Println("Nextcloud-Kontakte gelesen:", len(remoteContacts))
	matches, err := matchContacts(localContacts, remoteContacts)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Fehler:", err)
		return 1
	}
	fmt.Println("\n" + formatReport(matches) + "\n")
	if !*repair {
		fmt.Println("Reine Prüfung abgeschlossen; keine Daten verändert.")
		return 0
	}
	plannedUploads := 0
	plannedUpdates := 0
	for _, match := range matches {
		if match.Kind == "local_only" {
			plannedUploads++
		}
		if *update && match.Kind == "different" {
			plannedUpdates++
		}
	}
	fmt.Printf("Geplante Änderungen: %d neue Contacts, %d aktualisierte Contacts.\n", plannedUploads, plannedUpdates)
	fmt.Println("Es werden keine Contacts gelöscht.")
	if !*yes {
		answer, err := prompt("Reparatur jetzt ausführen? [j/N]: ")
		if err != nil {
			fmt.Fprintln(os.Stderr, "Fehler:", err)
			return 1
		}
		answer = strings.ToLower(answer)
		if answer != "j" && answer != "ja" && answer != "y" && answer != "yes" {
			fmt.Println("Abgebrochen; keine Daten verändert.")
			return 0
		}
	}
	outputDirectory := *output
	if outputDirectory == "" {
		workingDirectory, err := os.Getwd()
		if err != nil {
			fmt.Fprintln(os.Stderr, "Fehler:", err)
			return 1
		}
		outputDirectory = filepath.Join(workingDirectory, "kontakt-sync-ergebnis")
	}
	absoluteOutput, err := filepath.Abs(outputDirectory)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Fehler:", err)
		return 1
	}
	return repairContacts(client, book, database, localContacts, remoteContacts, matches, *update, absoluteOutput)
}

func main() {
	os.Exit(run())
}
