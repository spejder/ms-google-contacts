package sharedcontacts_test

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/spejder/ms-google-contacts/internal/contact"
	"github.com/spejder/ms-google-contacts/internal/sharedcontacts"
	"golang.org/x/oauth2"
)

const feedStart = `<?xml version='1.0' encoding='UTF-8'?>
<feed xmlns='http://www.w3.org/2005/Atom' xmlns:gd='http://schemas.google.com/g/2005'
 xmlns:gContact='http://schemas.google.com/contact/2008' xmlns:batch='http://schemas.google.com/gdata/batch'>`

// The first entry is from the documentation of the API.
const firstPage = feedStart + `
<link rel='self' href='https://www.google.com/m8/feeds/contacts/example.com/full'/>
<link rel='next' href='http://elsewhere.example.net/m8/feeds/contacts/example.com/full?start-index=2'/>
<entry>
  <id>https://www.google.com/m8/feeds/contacts/example.com/base/c9012de</id>
  <title type='text'>Fitzgerald</title>
  <gd:name><gd:fullName>Fitzgerald</gd:fullName></gd:name>
  <gd:phoneNumber rel='http://schemas.google.com/g/2005#home' primary='true'>456</gd:phoneNumber>
  <gd:extendedProperty name="pet" value="hamster" />
</entry></feed>`

const secondPage = feedStart + `
<entry gd:etag='&quot;abc&quot;'>
  <id>https://www.google.com/m8/feeds/contacts/example.com/base/2</id>
  <gd:email address='two@example.com'/>
  <gd:extendedProperty name="ms-partner-id" value="42" />
  <gd:extendedProperty name="ms-hash" value="h" />
</entry></feed>`

func client(t *testing.T, handler http.HandlerFunc) *sharedcontacts.Client {
	t.Helper()

	return clientWith(t, httptest.NewTestServer(t, handler).Client())
}

func clientWith(t *testing.T, httpClient *http.Client) *sharedcontacts.Client {
	t.Helper()

	c, err := sharedcontacts.New(httpClient, "http://example.com", "example.com")
	if err != nil {
		t.Fatal(err)
	}

	c.RetryDelay = time.Millisecond

	return c
}

func pagesHandler(t *testing.T) http.HandlerFunc {
	t.Helper()

	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/m8/feeds/contacts/example.com/full" {
			t.Errorf("unexpected path %q", r.URL.Path)
		}

		if got := r.Header.Get("GData-Version"); got != "3.0" { //nolint:canonicalheader
			t.Errorf("unexpected version %q", got)
		}

		if r.URL.Query().Get("start-index") == "2" {
			_, _ = io.WriteString(w, secondPage)
		} else {
			_, _ = io.WriteString(w, firstPage)
		}
	}
}

func TestList(t *testing.T) {
	t.Parallel()

	entries, err := client(t, pagesHandler(t)).List(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	want := []sharedcontacts.Entry{
		{ID: "https://www.google.com/m8/feeds/contacts/example.com/base/c9012de", Name: "Fitzgerald"},
		{
			ID:        "https://www.google.com/m8/feeds/contacts/example.com/base/2",
			ETag:      `"abc"`,
			Name:      "two@example.com",
			PartnerID: 42,
			Hash:      "h",
		},
	}
	if !slices.Equal(entries, want) {
		t.Errorf("got %+v, want %+v", entries, want)
	}
}

func TestExport(t *testing.T) {
	t.Parallel()

	output := &bytes.Buffer{}

	err := client(t, pagesHandler(t)).Export(t.Context(), output)
	if err != nil {
		t.Fatal(err)
	}

	document := struct {
		Feeds []struct {
			Entries []struct{} `xml:"entry"`
		} `xml:"feed"`
	}{}

	err = xml.Unmarshal(output.Bytes(), &document)
	if err != nil {
		t.Fatalf("the export is not valid XML: %v\n%s", err, output)
	}

	if len(document.Feeds) != 2 || !strings.Contains(output.String(), `name="pet" value="hamster"`) {
		t.Errorf("the export is not complete:\n%s", output)
	}
}

func TestReadRetries(t *testing.T) {
	t.Parallel()

	calls := 0
	c := client(t, func(w http.ResponseWriter, _ *http.Request) {
		calls++

		if calls < 3 {
			w.WriteHeader(http.StatusServiceUnavailable)

			return
		}

		_, _ = io.WriteString(w, secondPage)
	})

	entries, err := c.List(t.Context())
	if err != nil || len(entries) != 1 {
		t.Errorf("got %v, %v", entries, err)
	}
}

type roundTripper func(*http.Request) (*http.Response, error)

func (f roundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestNetworkErrors(t *testing.T) {
	t.Parallel()

	refused := &oauth2.RetrieveError{Response: &http.Response{StatusCode: http.StatusUnauthorized}}
	unavailable := &oauth2.RetrieveError{Response: &http.Response{StatusCode: http.StatusServiceUnavailable}}

	for name, tc := range map[string]struct {
		err   error
		calls int
	}{
		"connection reset":  {syscall.ECONNRESET, 5},
		"login unavailable": {unavailable, 5},
		"login refused":     {refused, 1},
	} {
		calls := 0
		c := clientWith(t, &http.Client{Transport: roundTripper(func(*http.Request) (*http.Response, error) {
			calls++

			return nil, tc.err
		})})

		_, err := c.List(t.Context())
		if !errors.Is(err, tc.err) || calls != tc.calls {
			t.Errorf("%s: got error %v after %d calls, want %d calls", name, err, calls, tc.calls)
		}
	}
}

func TestRefusedChangeHasNoPersonalData(t *testing.T) {
	t.Parallel()

	c := client(t, func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "rasmus@example.com is bad", http.StatusBadRequest)
	})

	_, err := c.Apply(t.Context(), []sharedcontacts.Operation{{Kind: sharedcontacts.Create, Contact: fullContact()}})
	if !errors.Is(err, sharedcontacts.ErrResponse) || strings.Contains(err.Error(), "rasmus") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestPermanentError(t *testing.T) {
	t.Parallel()

	calls := 0
	c := client(t, func(w http.ResponseWriter, _ *http.Request) {
		calls++

		http.Error(w, "not an admin", http.StatusForbidden)
	})

	_, err := c.List(t.Context())
	if err == nil || !strings.Contains(err.Error(), "not an admin") || calls != 1 {
		t.Errorf("got error %v after %d calls", err, calls)
	}
}

const leader = "Afdelingsleder"

func fullContact() contact.Contact {
	return contact.Contact{
		PartnerID:     42,
		GivenName:     "Rasmus",
		FamilyName:    "Klump & Søn",
		ScoutName:     "Bjørn",
		MemberNumber:  "123",
		Organizations: []string{"Test Gruppe", "Test Korps"},
		Email:         "rasmus@example.com",
		Mobile:        "+4512345678",
		Phone:         "+4587654321",
		Street:        "Skovvej 1",
		PostalCode:    "1234",
		City:          "Skovby",
		Birthday:      "2010-02-03",
		Relations:     []contact.Relation{{Label: "Barn af", Name: "Mor Klump"}, {Name: "Uden label"}},
		Functions: []contact.Function{
			{Name: leader, Unit: "Junior"}, {Name: leader, Unit: "Mini"},
		},
	}
}

//nolint:lll // Shorter lines are harder to compare with the documentation.
const wantEntries = `<entry><batch:id>0</batch:id><batch:operation type="insert"></batch:operation>` +
	`<category scheme="http://schemas.google.com/g/2005#kind" term="http://schemas.google.com/contact/2008#contact"></category>` +
	`<gd:name><gd:givenName>Rasmus</gd:givenName><gd:familyName>Klump &amp; Søn</gd:familyName>` +
	`<gd:fullName>Rasmus Klump &amp; Søn</gd:fullName></gd:name>` +
	`<gContact:nickname>Bjørn</gContact:nickname><gContact:birthday when="2010-02-03"></gContact:birthday>` +
	`<gContact:relation label="Barn af">Mor Klump</gContact:relation>` +
	`<gContact:userDefinedField key="Medlemsnummer" value="123"></gContact:userDefinedField>` +
	`<gContact:userDefinedField key="Afdelingsleder" value="Junior"></gContact:userDefinedField>` +
	`<gContact:userDefinedField key="Afdelingsleder" value="Mini"></gContact:userDefinedField>` +
	`<content type="text">Uden label</content>` +
	`<gd:email rel="http://schemas.google.com/g/2005#home" primary="true" address="rasmus@example.com" displayName="Rasmus Klump &amp; Søn"></gd:email>` +
	`<gd:phoneNumber rel="http://schemas.google.com/g/2005#mobile" primary="true">+4512345678</gd:phoneNumber>` +
	`<gd:phoneNumber rel="http://schemas.google.com/g/2005#home">+4587654321</gd:phoneNumber>` +
	`<gd:structuredPostalAddress rel="http://schemas.google.com/g/2005#home" primary="true"><gd:street>Skovvej 1</gd:street>` +
	`<gd:postcode>1234</gd:postcode><gd:city>Skovby</gd:city><gd:formattedAddress>Skovvej 1&#xA;1234 Skovby</gd:formattedAddress></gd:structuredPostalAddress>` +
	`<gd:organization rel="http://schemas.google.com/g/2005#work" primary="true"><gd:orgName>Test Gruppe</gd:orgName></gd:organization>` +
	`<gd:organization rel="http://schemas.google.com/g/2005#work"><gd:orgName>Test Korps</gd:orgName></gd:organization>` +
	`<gd:extendedProperty name="ms-partner-id" value="42"></gd:extendedProperty>` +
	`<gd:extendedProperty name="ms-hash" value="HASH"></gd:extendedProperty></entry>` +
	`<entry gd:etag="&#34;abc&#34;"><batch:id>1</batch:id><batch:operation type="delete"></batch:operation><id>http://id/2</id>` +
	`<category scheme="http://schemas.google.com/g/2005#kind" term="http://schemas.google.com/contact/2008#contact"></category></entry></feed>`

func TestApplyEncoding(t *testing.T) {
	t.Parallel()

	want := strings.Replace(wantEntries, "HASH", fullContact().Hash(), 1)

	c := client(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)

		if r.Method != http.MethodPost || r.URL.Path != "/m8/feeds/contacts/example.com/full/batch" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
		}

		if !strings.HasSuffix(string(body), want) {
			t.Errorf("got\n%s\nwant\n%s", body, want)
		}

		_, _ = io.WriteString(w, feedStart+
			`<entry><batch:id>1</batch:id><batch:status code='412' reason='rasmus@example.com is bad'/></entry>`+
			`<entry><batch:id>0</batch:id><batch:status code='201' reason='Created'/></entry></feed>`)
	})

	results, err := c.Apply(t.Context(), []sharedcontacts.Operation{
		{Kind: sharedcontacts.Create, Contact: fullContact()},
		{Kind: sharedcontacts.Delete, Entry: sharedcontacts.Entry{ID: "http://id/2", ETag: `"abc"`}},
	})
	if err != nil {
		t.Fatal(err)
	}

	if !results[0].OK() || results[1].OK() || results[1].Reason() != "Precondition Failed" {
		t.Errorf("unexpected results: %+v", results)
	}
}

//nolint:cyclop
func TestApplyBatchesAndRetries(t *testing.T) {
	t.Parallel()

	sizes := []int{}
	c := client(t, func(w http.ResponseWriter, r *http.Request) {
		request := struct {
			Entries []struct {
				ID string `xml:"id"`
			} `xml:"entry"`
		}{}

		_ = xml.NewDecoder(r.Body).Decode(&request)

		sizes = append(sizes, len(request.Entries))
		_, _ = io.WriteString(w, feedStart)

		for i := range request.Entries {
			code := http.StatusOK

			// The last entry of the first request fails once, and the
			// entry before it gets no answer.
			if len(sizes) == 1 && i == 98 {
				continue
			}

			if len(sizes) == 1 && i == 99 {
				code = http.StatusServiceUnavailable
			}

			_, _ = fmt.Fprintf(w, `<entry><batch:id>%d</batch:id><batch:status code='%d'/></entry>`, i, code)
		}

		_, _ = io.WriteString(w, `</feed>`)
	})

	operations := make([]sharedcontacts.Operation, 150)
	for i := range operations {
		operations[i] = sharedcontacts.Operation{Kind: sharedcontacts.Delete}
	}

	results, err := c.Apply(t.Context(), operations)
	if err != nil {
		t.Fatal(err)
	}

	if !slices.Equal(sizes, []int{100, 2, 50}) {
		t.Errorf("unexpected request sizes: %v", sizes)
	}

	for i, result := range results {
		if !result.OK() {
			t.Errorf("operation %d failed: %+v", i, result)
		}
	}
}
