package main

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	davNamespace     = "DAV:"
	carddavNamespace = "urn:ietf:params:xml:ns:carddav"
)

type AddressBook struct {
	Name string
	URL  string
}

type CardDAVError struct {
	Status  int
	Message string
}

func (err *CardDAVError) Error() string {
	return err.Message
}

type xmlNode struct {
	Name     string
	Text     string
	Children []*xmlNode
}

func parseXML(data []byte) (*xmlNode, error) {
	decoder := xml.NewDecoder(bytes.NewReader(data))
	var root *xmlNode
	stack := []*xmlNode{}
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		switch value := token.(type) {
		case xml.StartElement:
			node := &xmlNode{Name: value.Name.Local}
			if len(stack) > 0 {
				parent := stack[len(stack)-1]
				parent.Children = append(parent.Children, node)
			} else if root == nil {
				root = node
			}
			stack = append(stack, node)
		case xml.CharData:
			if len(stack) > 0 {
				stack[len(stack)-1].Text += string(value)
			}
		case xml.EndElement:
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		}
	}
	if root == nil {
		return nil, fmt.Errorf("leeres XML-Dokument")
	}
	return root, nil
}

func descendants(node *xmlNode, name string) []*xmlNode {
	result := []*xmlNode{}
	if node == nil {
		return result
	}
	if node.Name == name {
		result = append(result, node)
	}
	for _, child := range node.Children {
		result = append(result, descendants(child, name)...)
	}
	return result
}

func firstDescendant(node *xmlNode, name string) *xmlNode {
	items := descendants(node, name)
	if len(items) == 0 {
		return nil
	}
	return items[0]
}

func child(node *xmlNode, name string) *xmlNode {
	if node == nil {
		return nil
	}
	for _, child := range node.Children {
		if child.Name == name {
			return child
		}
	}
	return nil
}

func allText(node *xmlNode) string {
	if node == nil {
		return ""
	}
	text := node.Text
	for _, child := range node.Children {
		text += allText(child)
	}
	return text
}

func nodeText(node *xmlNode) string {
	if node == nil {
		return ""
	}
	return strings.TrimSpace(allText(node))
}

func davRoot(server string) (string, error) {
	value := strings.TrimSpace(server)
	if value == "" {
		return "", fmt.Errorf("Nextcloud-URL darf nicht leer sein")
	}
	if !strings.HasPrefix(value, "https://") && !strings.HasPrefix(value, "http://") {
		value = "https://" + value
	}
	value = strings.TrimRight(value, "/")
	marker := "/remote.php/dav"
	if index := strings.Index(value, marker); index >= 0 {
		value = value[:index] + marker
	} else {
		value += marker
	}
	return value + "/", nil
}

func absoluteURL(base, href string) string {
	baseURL, err := url.Parse(base)
	if err != nil {
		return href
	}
	reference, err := url.Parse(strings.TrimSpace(href))
	if err != nil {
		return href
	}
	return baseURL.ResolveReference(reference).String()
}

func xmlRequestBody(propertyName string) []byte {
	property := ""
	switch propertyName {
	case "current-user-principal":
		property = "<d:current-user-principal/>"
	case "addressbook-home-set":
		property = "<c:addressbook-home-set/>"
	case "addressbooks":
		property = "<d:resourcetype/><d:displayname/>"
	case "card":
		property = "<d:getetag/><d:resourcetype/>"
	default:
		return nil
	}
	return []byte(fmt.Sprintf(`<?xml version="1.0" encoding="utf-8"?><d:propfind xmlns:d="%s" xmlns:c="%s"><d:prop>%s</d:prop></d:propfind>`, davNamespace, carddavNamespace, property))
}

type CardDAVClient struct {
	Server     string
	DavRoot    string
	Username   string
	Password   string
	HTTPClient *http.Client
}

func NewCardDAVClient(server, username, password string) (*CardDAVClient, error) {
	root, err := davRoot(server)
	if err != nil {
		return nil, err
	}
	return &CardDAVClient{
		Server:   server,
		DavRoot:  root,
		Username: username,
		Password: password,
		HTTPClient: &http.Client{
			Timeout: 30 * time.Second,
		},
	}, nil
}

func (client *CardDAVClient) request(method, requestURL string, body []byte, headers map[string]string) (int, http.Header, []byte, error) {
	request, err := http.NewRequest(method, requestURL, bytes.NewReader(body))
	if err != nil {
		return 0, nil, nil, err
	}
	request.SetBasicAuth(client.Username, client.Password)
	request.Header.Set("User-Agent", "Thunderbird-Nextcloud-KontaktSync/2.0")
	request.Header.Set("Accept", "*/*")
	for key, value := range headers {
		request.Header.Set(key, value)
	}
	httpClient := client.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}
	response, err := httpClient.Do(request)
	if err != nil {
		return 0, nil, nil, err
	}
	defer response.Body.Close()
	responseBody, err := io.ReadAll(response.Body)
	if err != nil {
		return 0, nil, nil, err
	}
	return response.StatusCode, response.Header, responseBody, nil
}

func (client *CardDAVClient) propfind(requestURL, propertyName, depth string) (*xmlNode, error) {
	status, _, body, err := client.request("PROPFIND", requestURL, xmlRequestBody(propertyName), map[string]string{
		"Depth":        depth,
		"Content-Type": "application/xml; charset=utf-8",
	})
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK && status != http.StatusMultiStatus {
		return nil, &CardDAVError{Status: status, Message: fmt.Sprintf("PROPFIND liefert Status %d: %s", status, requestURL)}
	}
	return parseXML(body)
}

func (client *CardDAVClient) DiscoverAddressBooks() ([]AddressBook, error) {
	root, err := client.propfind(client.DavRoot, "current-user-principal", "0")
	if err != nil {
		return nil, err
	}
	principal := firstDescendant(root, "current-user-principal")
	principalHref := nodeText(child(principal, "href"))
	if principalHref == "" {
		return nil, fmt.Errorf("Nextcloud hat keinen aktuellen Benutzerprincipal zurückgegeben")
	}
	principalURL := absoluteURL(client.DavRoot, principalHref)
	principalRoot, err := client.propfind(principalURL, "addressbook-home-set", "0")
	if err != nil {
		return nil, err
	}
	home := firstDescendant(principalRoot, "addressbook-home-set")
	homeHref := nodeText(child(home, "href"))
	if homeHref == "" {
		return nil, fmt.Errorf("Nextcloud hat keinen CardDAV-Adressbuch-Speicher zurückgegeben")
	}
	homeURL := absoluteURL(principalURL, homeHref)
	if !strings.HasSuffix(homeURL, "/") {
		homeURL += "/"
	}
	listing, err := client.propfind(homeURL, "addressbooks", "1")
	if err != nil {
		return nil, err
	}
	books := []AddressBook{}
	for _, response := range descendants(listing, "response") {
		href := nodeText(child(response, "href"))
		if href == "" || firstDescendant(response, "addressbook") == nil {
			continue
		}
		name := nodeText(firstDescendant(response, "displayname"))
		bookURL := absoluteURL(homeURL, href)
		if !strings.HasSuffix(bookURL, "/") {
			bookURL += "/"
		}
		if name == "" {
			name = strings.TrimRight(bookURL, "/")
			name = name[strings.LastIndex(name, "/")+1:]
		}
		books = append(books, AddressBook{Name: name, URL: bookURL})
	}
	if len(books) == 0 {
		return nil, fmt.Errorf("keine CardDAV-Adressbücher auf dem Nextcloud-Server gefunden")
	}
	return books, nil
}

func (client *CardDAVClient) VerifyAddressBook(requestURL string) (AddressBook, error) {
	if !strings.HasSuffix(requestURL, "/") {
		requestURL += "/"
	}
	root, err := client.propfind(requestURL, "addressbooks", "0")
	if err != nil {
		return AddressBook{}, err
	}
	name := nodeText(firstDescendant(root, "displayname"))
	if name == "" {
		name = "Kontakte"
	}
	return AddressBook{Name: name, URL: requestURL}, nil
}

func (client *CardDAVClient) reportAllContacts(book AddressBook) ([]byte, error) {
	body := []byte(fmt.Sprintf(`<?xml version="1.0" encoding="utf-8"?><c:addressbook-query xmlns:d="%s" xmlns:c="%s"><d:prop><d:getetag/><c:address-data/></d:prop><c:filter><c:comp-filter name="VCARD"/></c:filter></c:addressbook-query>`, davNamespace, carddavNamespace))
	status, _, responseBody, err := client.request("REPORT", book.URL, body, map[string]string{
		"Depth":        "1",
		"Content-Type": "application/xml; charset=utf-8",
	})
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK && status != http.StatusMultiStatus {
		return nil, &CardDAVError{Status: status, Message: fmt.Sprintf("CardDAV-REPORT liefert Status %d: %s", status, book.URL)}
	}
	return responseBody, nil
}

func (client *CardDAVClient) ParseReport(book AddressBook, body []byte) ([]Contact, error) {
	root, err := parseXML(body)
	if err != nil {
		return nil, err
	}
	contacts := []Contact{}
	type missingContact struct {
		url  string
		etag string
	}
	missing := []missingContact{}
	for _, response := range descendants(root, "response") {
		href := nodeText(child(response, "href"))
		if href == "" {
			continue
		}
		contactURL := absoluteURL(book.URL, href)
		etag := ""
		vcard := ""
		for _, propstat := range descendants(response, "propstat") {
			status := nodeText(child(propstat, "status"))
			if !strings.Contains(status, " 200 ") && !strings.HasPrefix(status, "200 ") {
				continue
			}
			prop := child(propstat, "prop")
			if prop == nil {
				continue
			}
			if value := nodeText(child(prop, "getetag")); value != "" {
				etag = value
			}
			if addressData := child(prop, "address-data"); addressData != nil {
				vcard = allText(addressData)
			}
		}
		if strings.TrimSpace(vcard) != "" {
			contact, err := contactFromVCard(vcard, contactURL, false)
			if err != nil {
				return nil, err
			}
			contact.Href = contactURL
			contact.ETag = etag
			contacts = append(contacts, contact)
		} else {
			missing = append(missing, missingContact{url: contactURL, etag: etag})
		}
	}
	for _, item := range missing {
		contact, err := client.getContact(item.url, item.etag)
		if err != nil {
			return nil, err
		}
		contacts = append(contacts, contact)
	}
	return contacts, nil
}

func (client *CardDAVClient) getContact(requestURL, etag string) (Contact, error) {
	status, headers, body, err := client.request("GET", requestURL, nil, map[string]string{"Accept": "text/vcard"})
	if err != nil {
		return Contact{}, err
	}
	if status != http.StatusOK {
		return Contact{}, &CardDAVError{Status: status, Message: fmt.Sprintf("GET liefert Status %d: %s", status, requestURL)}
	}
	contact, err := contactFromVCard(string(body), requestURL, false)
	if err != nil {
		return Contact{}, err
	}
	contact.Href = requestURL
	contact.ETag = etag
	if contact.ETag == "" {
		contact.ETag = headers.Get("ETag")
	}
	return contact, nil
}

func (client *CardDAVClient) FetchContacts(book AddressBook) ([]Contact, error) {
	body, err := client.reportAllContacts(book)
	if err == nil {
		return client.ParseReport(book, body)
	}
	var statusError *CardDAVError
	if errors.As(err, &statusError) {
		switch statusError.Status {
		case http.StatusBadRequest, http.StatusForbidden, http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusNotImplemented:
			return client.fetchContactsWithPropfind(book)
		}
	}
	return nil, err
}

func (client *CardDAVClient) fetchContactsWithPropfind(book AddressBook) ([]Contact, error) {
	root, err := client.propfind(book.URL, "card", "1")
	if err != nil {
		return nil, err
	}
	contacts := []Contact{}
	for _, response := range descendants(root, "response") {
		href := nodeText(child(response, "href"))
		if href == "" || firstDescendant(response, "collection") != nil {
			continue
		}
		contactURL := absoluteURL(book.URL, href)
		etag := nodeText(firstDescendant(response, "getetag"))
		contact, err := client.getContact(contactURL, etag)
		if err != nil {
			return nil, err
		}
		contacts = append(contacts, contact)
	}
	return contacts, nil
}

func (client *CardDAVClient) PutContact(book AddressBook, contact Contact, etag, href string) error {
	requestURL := ""
	headers := map[string]string{}
	if etag != "" || href != "" {
		if etag == "" || href == "" {
			return fmt.Errorf("für eine Aktualisierung werden ETag und Server-URL gemeinsam benötigt")
		}
		requestURL = href
		headers["If-Match"] = etag
	} else {
		if contact.UID == "" {
			return fmt.Errorf("Kontakt ohne UID kann nicht hochgeladen werden: %s", contact.SourceID)
		}
		requestURL = book.URL + url.PathEscape(contact.UID) + ".vcf"
		headers["If-None-Match"] = "*"
	}
	headers["Content-Type"] = "text/vcard; charset=utf-8"
	data := []byte(strings.ReplaceAll(normalizeNewlines(contact.VCard), "\n", "\r\n"))
	status, _, _, err := client.request("PUT", requestURL, data, headers)
	if err != nil {
		return err
	}
	if status != http.StatusOK && status != http.StatusCreated && status != http.StatusNoContent {
		return &CardDAVError{Status: status, Message: fmt.Sprintf("PUT liefert Status %d: %s", status, requestURL)}
	}
	return nil
}
