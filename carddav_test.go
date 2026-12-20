package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

const principalXML = `<?xml version="1.0"?><d:multistatus xmlns:d="DAV:"><d:response><d:propstat><d:prop><d:current-user-principal><d:href>/remote.php/dav/principals/users/benutzer/</d:href></d:current-user-principal></d:prop></d:propstat></d:response></d:multistatus>`

const homeXML = `<?xml version="1.0"?><d:multistatus xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:carddav"><d:response><d:propstat><d:prop><c:addressbook-home-set><d:href>/remote.php/dav/addressbooks/users/benutzer/</d:href></c:addressbook-home-set></d:prop></d:propstat></d:response></d:multistatus>`

const listingXML = `<?xml version="1.0"?><d:multistatus xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:carddav"><d:response><d:href>/remote.php/dav/addressbooks/users/benutzer/kontakte/</d:href><d:propstat><d:prop><d:resourcetype><d:collection/><c:addressbook/></d:resourcetype><d:displayname>Kontakte</d:displayname></d:prop></d:propstat></d:response></d:multistatus>`

func TestXMLRequestBodyIsValid(t *testing.T) {
	if _, err := parseXML(xmlRequestBody("addressbooks")); err != nil {
		t.Fatal(err)
	}
}

func TestCardDAVFlow(t *testing.T) {
	collection := "/remote.php/dav/addressbooks/users/benutzer/kontakte/"
	reportXML := `<?xml version="1.0"?><d:multistatus xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:carddav"><d:response><d:href>` + collection + `123.vcf</d:href><d:propstat><d:prop><d:getetag>"etag-1"</d:getetag><c:address-data>` + testVCard + `</c:address-data></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response></d:multistatus>`
	putHeaders := []http.Header{}
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		username, password, ok := request.BasicAuth()
		if !ok || username != "benutzer" || password != "passwort" {
			writer.WriteHeader(http.StatusUnauthorized)
			return
		}
		writer.Header().Set("Content-Type", "application/xml")
		switch request.URL.Path {
		case "/remote.php/dav/":
			writer.WriteHeader(http.StatusMultiStatus)
			fmt.Fprint(writer, principalXML)
		case "/remote.php/dav/principals/users/benutzer/":
			writer.WriteHeader(http.StatusMultiStatus)
			fmt.Fprint(writer, homeXML)
		case "/remote.php/dav/addressbooks/users/benutzer/":
			writer.WriteHeader(http.StatusMultiStatus)
			fmt.Fprint(writer, listingXML)
		case collection:
			if request.Method != "REPORT" {
				writer.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			writer.WriteHeader(http.StatusMultiStatus)
			fmt.Fprint(writer, reportXML)
		case collection + "123.vcf":
			if request.Method != "PUT" {
				writer.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			putHeaders = append(putHeaders, request.Header.Clone())
			writer.WriteHeader(http.StatusCreated)
		default:
			writer.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	client, err := NewCardDAVClient(server.URL, "benutzer", "passwort")
	if err != nil {
		t.Fatal(err)
	}
	books, err := client.DiscoverAddressBooks()
	if err != nil {
		t.Fatal(err)
	}
	if len(books) != 1 || books[0].Name != "Kontakte" {
		t.Fatalf("Adressbücher = %#v", books)
	}
	contacts, err := client.FetchContacts(books[0])
	if err != nil {
		t.Fatal(err)
	}
	if len(contacts) != 1 || contacts[0].UID != "123" || contacts[0].ETag != `"etag-1"` {
		t.Fatalf("Kontakte = %#v", contacts)
	}
	if err := client.PutContact(books[0], contacts[0], "", ""); err != nil {
		t.Fatal(err)
	}
	if err := client.PutContact(books[0], contacts[0], contacts[0].ETag, contacts[0].Href); err != nil {
		t.Fatal(err)
	}
	if len(putHeaders) != 2 {
		t.Fatalf("PUT-Anfragen = %d", len(putHeaders))
	}
	if putHeaders[0].Get("If-None-Match") != "*" {
		t.Errorf("If-None-Match = %q", putHeaders[0].Get("If-None-Match"))
	}
	if putHeaders[1].Get("If-Match") != `"etag-1"` {
		t.Errorf("If-Match = %q", putHeaders[1].Get("If-Match"))
	}
}

func TestUpdateRequiresETagAndHref(t *testing.T) {
	contact, err := contactFromVCard(testVCard, "123", false)
	if err != nil {
		t.Fatal(err)
	}
	client := &CardDAVClient{}
	if err := client.PutContact(AddressBook{}, contact, "etag", ""); err == nil {
		t.Fatal("erwarteter Fehler wurde nicht zurückgegeben")
	}
}
