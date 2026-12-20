package main

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
)

type Contact struct {
	UID         string
	DisplayName string
	Emails      []string
	VCard       string
	SourceID    string
	Href        string
	ETag        string
}

type VCardParam struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

type VCardProperty struct {
	Name   string       `json:"name"`
	Params []VCardParam `json:"params"`
	Value  string       `json:"value"`
}

type ContactMatch struct {
	Kind   string
	Local  *Contact
	Remote *Contact
	Reason string
}

var escapedValuePattern = regexp.MustCompile(`\\(.)`)

func normalizeNewlines(text string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	return strings.ReplaceAll(text, "\r", "\n")
}

func unfoldVCard(text string) []string {
	lines := []string{}
	for _, line := range strings.Split(normalizeNewlines(text), "\n") {
		if (strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")) && len(lines) > 0 {
			lines[len(lines)-1] += line[1:]
		} else if strings.TrimSpace(line) != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

func splitContentLine(line string) (string, string) {
	quoted := false
	escaped := false
	for index := 0; index < len(line); index++ {
		char := line[index]
		if escaped {
			escaped = false
			continue
		}
		if char == '\\' {
			escaped = true
			continue
		}
		if char == '"' {
			quoted = !quoted
			continue
		}
		if char == ':' && !quoted {
			return line[:index], line[index+1:]
		}
	}
	return line, ""
}

func splitUnquoted(text string, delimiter byte) []string {
	parts := []string{}
	start := 0
	quoted := false
	escaped := false
	for index := 0; index < len(text); index++ {
		char := text[index]
		if escaped {
			escaped = false
			continue
		}
		if char == '\\' {
			escaped = true
			continue
		}
		if char == '"' {
			quoted = !quoted
			continue
		}
		if char == delimiter && !quoted {
			parts = append(parts, text[start:index])
			start = index + 1
		}
	}
	return append(parts, text[start:])
}

func decodeVCardValue(value string) string {
	return escapedValuePattern.ReplaceAllStringFunc(value, func(match string) string {
		if len(match) == 2 && (match[1] == 'n' || match[1] == 'N') {
			return "\n"
		}
		if len(match) == 2 {
			return match[1:]
		}
		return match
	})
}

func escapeVCardText(value string) string {
	return strings.NewReplacer(
		"\\", "\\\\",
		"\n", "\\n",
		";", "\\;",
		",", "\\,",
	).Replace(value)
}

func parseContentLine(line string) (string, []VCardParam, string) {
	line = strings.TrimLeft(line, " \t")
	left, value := splitContentLine(line)
	segments := splitUnquoted(left, ';')
	name := strings.ToUpper(strings.TrimSpace(segments[0]))
	params := []VCardParam{}
	for _, segment := range segments[1:] {
		key := segment
		paramValue := ""
		if index := strings.Index(segment, "="); index >= 0 {
			key = segment[:index]
			paramValue = segment[index+1:]
		}
		paramValue = strings.TrimSpace(paramValue)
		if len(paramValue) >= 2 && paramValue[0] == '"' && paramValue[len(paramValue)-1] == '"' {
			paramValue = paramValue[1 : len(paramValue)-1]
		}
		params = append(params, VCardParam{Key: strings.ToUpper(key), Value: strings.ToUpper(paramValue)})
	}
	sort.Slice(params, func(i, j int) bool {
		if params[i].Key == params[j].Key {
			return params[i].Value < params[j].Value
		}
		return params[i].Key < params[j].Key
	})
	return name, params, value
}

func parseVCardProperties(text string) ([]VCardProperty, error) {
	lines := unfoldVCard(text)
	begin := -1
	end := -1
	beginCount := 0
	endCount := 0
	for index, line := range lines {
		switch strings.ToUpper(strings.TrimSpace(line)) {
		case "BEGIN:VCARD":
			begin = index
			beginCount++
		case "END:VCARD":
			end = index
			endCount++
		}
	}
	if beginCount != 1 || endCount != 1 || begin >= end {
		return nil, fmt.Errorf("ungültige vCard: BEGIN:VCARD und END:VCARD müssen genau einmal vorhanden sein")
	}
	properties := []VCardProperty{}
	for _, line := range lines[begin+1 : end] {
		name, params, value := parseContentLine(line)
		properties = append(properties, VCardProperty{Name: name, Params: params, Value: decodeVCardValue(value)})
	}
	return properties, nil
}

func ensureVCardFields(text, uid, displayName string) string {
	lines := unfoldVCard(text)
	if len(lines) == 0 || strings.ToUpper(strings.TrimSpace(lines[0])) != "BEGIN:VCARD" {
		lines = append([]string{"BEGIN:VCARD"}, lines...)
	}
	begin := -1
	end := -1
	for index, line := range lines {
		switch strings.ToUpper(strings.TrimSpace(line)) {
		case "BEGIN:VCARD":
			if begin < 0 {
				begin = index
			}
		case "END:VCARD":
			if end < 0 {
				end = index
			}
		}
	}
	if end < 0 {
		lines = append(lines, "END:VCARD")
		end = len(lines) - 1
	}
	body := append([]string{}, lines[begin+1:end]...)
	names := map[string]bool{}
	for _, line := range body {
		name, _, _ := parseContentLine(line)
		names[name] = true
	}
	if !names["VERSION"] {
		body = append([]string{"VERSION:4.0"}, body...)
		names["VERSION"] = true
	}
	if !names["UID"] {
		position := 0
		if names["VERSION"] {
			position = 1
		}
		body = append(body, "")
		copy(body[position+1:], body[position:])
		body[position] = "UID:" + uid
		names["UID"] = true
	}
	if !names["FN"] {
		position := 0
		if len(body) > 0 {
			name, _, _ := parseContentLine(body[0])
			if name == "VERSION" {
				position = 1
			}
		}
		if len(body) > 1 {
			name, _, _ := parseContentLine(body[1])
			if name == "UID" {
				position = 2
			}
		}
		body = append(body, "")
		copy(body[position+1:], body[position:])
		body[position] = "FN:" + escapeVCardText(displayName)
	}
	result := append([]string{}, lines[:begin+1]...)
	result = append(result, body...)
	result = append(result, lines[end:]...)
	return strings.Join(result, "\n") + "\n"
}

func normalizeEmailParams(name string, params []VCardParam) []VCardParam {
	unique := map[[2]string]bool{}
	for _, param := range params {
		if param.Key == "TYPE" {
			for _, item := range strings.Split(param.Value, ",") {
				switch {
				case item == "PREF":
					unique[[2]string{"PREF", "1"}] = true
				case name == "EMAIL" && item == "INTERNET":
				default:
					unique[[2]string{"TYPE", item}] = true
				}
			}
		} else {
			unique[[2]string{param.Key, param.Value}] = true
		}
	}
	normalized := []VCardParam{}
	for key := range unique {
		normalized = append(normalized, VCardParam{Key: key[0], Value: key[1]})
	}
	sort.Slice(normalized, func(i, j int) bool {
		if normalized[i].Key == normalized[j].Key {
			return normalized[i].Value < normalized[j].Value
		}
		return normalized[i].Key < normalized[j].Key
	})
	return normalized
}

func canonicalVCard(text string) (string, error) {
	properties, err := parseVCardProperties(text)
	if err != nil {
		return "", err
	}
	normalized := []VCardProperty{}
	for _, property := range properties {
		if property.Name == "REV" || property.Name == "PRODID" || property.Name == "VERSION" {
			continue
		}
		property.Params = normalizeEmailParams(property.Name, property.Params)
		normalized = append(normalized, property)
	}
	sort.Slice(normalized, func(i, j int) bool {
		left, _ := json.Marshal(normalized[i])
		right, _ := json.Marshal(normalized[j])
		return string(left) < string(right)
	})
	encoded, err := json.Marshal(normalized)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

func newUID() string {
	bytes := make([]byte, 16)
	if _, err := rand.Read(bytes); err != nil {
		return fmt.Sprintf("contact-%d", time.Now().UnixNano())
	}
	bytes[6] = (bytes[6] & 0x0f) | 0x40
	bytes[8] = (bytes[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", bytes[0:4], bytes[4:6], bytes[6:8], bytes[8:10], bytes[10:16])
}

func contactFromVCard(vcard, sourceID string, requireUID bool) (Contact, error) {
	properties, err := parseVCardProperties(vcard)
	if err != nil {
		return Contact{}, err
	}
	uid := ""
	displayName := ""
	emails := []string{}
	for _, property := range properties {
		switch property.Name {
		case "UID":
			if uid == "" {
				uid = property.Value
			}
		case "FN":
			if displayName == "" {
				displayName = property.Value
			}
		case "EMAIL":
			emails = append(emails, property.Value)
		}
	}
	if requireUID {
		if uid == "" {
			uid = sourceID
		}
		if uid == "" {
			uid = newUID()
		}
		if displayName == "" {
			displayName = uid
		}
		vcard = ensureVCardFields(vcard, uid, displayName)
		properties, err = parseVCardProperties(vcard)
		if err != nil {
			return Contact{}, err
		}
		uid = ""
		displayName = ""
		emails = []string{}
		for _, property := range properties {
			switch property.Name {
			case "UID":
				if uid == "" {
					uid = property.Value
				}
			case "FN":
				if displayName == "" {
					displayName = property.Value
				}
			case "EMAIL":
				emails = append(emails, property.Value)
			}
		}
	}
	if displayName == "" {
		displayName = uid
	}
	if displayName == "" {
		displayName = sourceID
	}
	return Contact{UID: uid, DisplayName: displayName, Emails: emails, VCard: vcard, SourceID: sourceID}, nil
}

func normalizeEmail(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}

func emailSet(contact *Contact) map[string]bool {
	result := map[string]bool{}
	for _, email := range contact.Emails {
		if normalized := normalizeEmail(email); normalized != "" {
			result[normalized] = true
		}
	}
	return result
}

func matchContacts(localContacts, remoteContacts []Contact) ([]ContactMatch, error) {
	matches := []ContactMatch{}
	usedRemote := map[int]bool{}
	remoteByUID := map[string]int{}
	for index, contact := range remoteContacts {
		if contact.UID != "" {
			remoteByUID[contact.UID] = index
		}
	}
	for localIndex := range localContacts {
		local := &localContacts[localIndex]
		remoteIndex, found := remoteByUID[local.UID]
		reason := "UID"
		if found && usedRemote[remoteIndex] {
			matches = append(matches, ContactMatch{Kind: "conflict", Local: local, Remote: &remoteContacts[remoteIndex], Reason: "Diese UID wurde bereits einem anderen Thunderbird-Kontakt zugeordnet."})
			continue
		}
		if !found {
			localEmails := emailSet(local)
			candidates := []int{}
			for remoteIndex := range remoteContacts {
				if usedRemote[remoteIndex] {
					continue
				}
				remoteEmails := emailSet(&remoteContacts[remoteIndex])
				for email := range localEmails {
					if remoteEmails[email] {
						candidates = append(candidates, remoteIndex)
						break
					}
				}
			}
			switch len(candidates) {
			case 1:
				remoteIndex = candidates[0]
				found = true
				reason = "E-Mail"
			case 0:
			default:
				matches = append(matches, ContactMatch{Kind: "conflict", Local: local, Reason: "Mehrdeutige E-Mail-Übereinstimmung auf Nextcloud."})
				continue
			}
		}
		if !found {
			matches = append(matches, ContactMatch{Kind: "local_only", Local: local})
			continue
		}
		usedRemote[remoteIndex] = true
		remote := &remoteContacts[remoteIndex]
		if reason == "E-Mail" && local.UID != remote.UID {
			matches = append(matches, ContactMatch{Kind: "conflict", Local: local, Remote: remote, Reason: "Gleiche E-Mail, aber unterschiedliche UID; automatischer Abgleich übersprungen."})
			continue
		}
		localCanonical, err := canonicalVCard(local.VCard)
		if err != nil {
			return nil, err
		}
		remoteCanonical, err := canonicalVCard(remote.VCard)
		if err != nil {
			return nil, err
		}
		if localCanonical == remoteCanonical {
			matches = append(matches, ContactMatch{Kind: "synchronized", Local: local, Remote: remote, Reason: reason})
		} else {
			matches = append(matches, ContactMatch{Kind: "different", Local: local, Remote: remote, Reason: reason})
		}
	}
	for index := range remoteContacts {
		if !usedRemote[index] {
			matches = append(matches, ContactMatch{Kind: "remote_only", Remote: &remoteContacts[index]})
		}
	}
	return matches, nil
}

var kindLabels = map[string]string{
	"synchronized": "Synchronisiert",
	"different":    "Unterschiedlich",
	"local_only":   "Nur in Thunderbird",
	"remote_only":  "Nur in Nextcloud",
	"conflict":     "Konflikt",
}

func contactLabel(contact *Contact) string {
	if contact == nil {
		return ""
	}
	name := contact.DisplayName
	if name == "" {
		name = contact.UID
	}
	if name == "" {
		name = contact.SourceID
	}
	if len(contact.Emails) > 0 {
		return fmt.Sprintf("%s <%s>", name, strings.Join(contact.Emails, ", "))
	}
	return name
}

func formatReport(matches []ContactMatch) string {
	counts := map[string]int{}
	for _, match := range matches {
		counts[match.Kind]++
	}
	lines := []string{
		fmt.Sprintf("Synchronisiert: %d", counts["synchronized"]),
		fmt.Sprintf("Nur in Thunderbird: %d", counts["local_only"]),
		fmt.Sprintf("Nur in Nextcloud: %d", counts["remote_only"]),
		fmt.Sprintf("Unterschiedlich: %d", counts["different"]),
		fmt.Sprintf("Konflikte: %d", counts["conflict"]),
		"",
	}
	for _, match := range matches {
		if match.Kind == "synchronized" {
			continue
		}
		contact := match.Local
		if contact == nil {
			contact = match.Remote
		}
		if contact == nil {
			continue
		}
		lines = append(lines, fmt.Sprintf("[%s] %s", kindLabels[match.Kind], contactLabel(contact)))
		if match.Reason != "" {
			lines = append(lines, "  Hinweis: "+match.Reason)
		}
	}
	return strings.Join(lines, "\n")
}
