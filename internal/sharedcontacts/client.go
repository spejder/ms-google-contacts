// Package sharedcontacts is a client for the Google Workspace Domain
// Shared Contacts API.
//
// See https://developers.google.com/workspace/admin/domain-shared-contacts/overview
package sharedcontacts

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/spejder/ms-google-contacts/internal/contact"
	"golang.org/x/oauth2"
)

const (
	// Scope is the OAuth scope that the API needs.
	Scope = "https://www.google.com/m8/feeds"

	// DefaultURL is the address of the API.
	DefaultURL = "https://www.google.com"

	// batchSize is the maximum number of operations in one request.
	batchSize = 100

	// pageSize is the number of contacts we ask for in one request.
	pageSize = 1000

	// maxAttempts is the number of times we try the same request.
	maxAttempts = 5

	// maxErrorBody is the number of bytes we keep of an error response.
	maxErrorBody = 500

	defaultRetryDelay = 2 * time.Second
)

// ErrResponse is returned when Google answers with something unexpected.
var ErrResponse = errors.New("unexpected response from Google")

// Kind is a type of change.
type Kind string

// The types of changes.
const (
	Create Kind = "create"
	Update Kind = "update"
	Delete Kind = "delete"
)

// Entry is a shared contact that exists in Google.
type Entry struct {
	ID   string
	ETag string
	Name string
	// PartnerID is 0 if this tool did not create the contact.
	PartnerID int64
	Hash      string
}

// Operation is a change to one shared contact.
type Operation struct {
	Kind Kind
	// Contact is the wanted content. It is not used by Delete.
	Contact contact.Contact
	// Entry is the existing contact. It is not used by Create.
	Entry Entry
}

// PartnerID identifies the person that the operation is for.
func (o Operation) PartnerID() int64 {
	if o.Kind == Delete {
		return o.Entry.PartnerID
	}

	return o.Contact.PartnerID
}

// Result is the outcome of an operation.
type Result struct {
	// Code is an HTTP status code, or 0 if Google did not answer.
	Code int
}

// Reason explains the code. It is not the text from Google, because that
// can repeat personal data, and the reason goes in the log.
func (r Result) Reason() string {
	if r.Code == 0 {
		return "no answer for this contact"
	}

	return http.StatusText(r.Code)
}

// OK reports if the operation succeeded.
func (r Result) OK() bool {
	return r.Code >= http.StatusOK && r.Code < http.StatusMultipleChoices
}

// Gone reports if the contact does not exist anymore.
func (r Result) Gone() bool {
	return r.Code == http.StatusNotFound || r.Code == http.StatusGone
}

func (r Result) temporary() bool {
	return r.Code == 0 || temporary(r.Code)
}

// Client reads and writes the shared contacts of one domain.
type Client struct {
	// RetryDelay is the delay before the first retry. The delay doubles
	// for each retry after that.
	RetryDelay time.Duration

	http   *http.Client
	base   *url.URL
	domain string
}

// New creates a client. The HTTP client must add the credentials.
func New(httpClient *http.Client, baseURL, domain string) (*Client, error) {
	base, err := url.Parse(baseURL)
	if err != nil {
		return nil, fmt.Errorf("parsing the Google URL: %w", err)
	}

	return &Client{RetryDelay: defaultRetryDelay, http: httpClient, base: base, domain: domain}, nil
}

// List returns all shared contacts of the domain.
func (c *Client) List(ctx context.Context) ([]Entry, error) {
	entries := []Entry{}

	err := c.pages(ctx, func(_ []byte, feed feedIn) error {
		for _, entry := range feed.Entries {
			entries = append(entries, entry.entry())
		}

		return nil
	})

	return entries, err
}

// Export writes all shared contacts as XML, exactly as Google returns
// them. Each page from Google becomes a feed element in the document.
func (c *Client) Export(ctx context.Context, w io.Writer) error {
	_, err := io.WriteString(w, xml.Header+"<feeds>\n")
	if err != nil {
		return fmt.Errorf("writing the export: %w", err)
	}

	err = c.pages(ctx, func(body []byte, _ feedIn) error {
		_, err := fmt.Fprintf(w, "%s\n", withoutDeclaration(body))
		if err != nil {
			return fmt.Errorf("writing the export: %w", err)
		}

		return nil
	})
	if err != nil {
		return err
	}

	_, err = io.WriteString(w, "</feeds>\n")
	if err != nil {
		return fmt.Errorf("writing the export: %w", err)
	}

	return nil
}

// Apply sends the operations and returns one result per operation.
//
// It tries operations again if the error is temporary. A create can then
// happen twice, if Google did the work but the answer was lost. The next
// run removes such duplicates.
//
// If it returns an error, the results are valid for the operations that
// were sent before the error.
func (c *Client) Apply(ctx context.Context, operations []Operation) ([]Result, error) {
	results := make([]Result, len(operations))

	for start := 0; start < len(operations); start += batchSize {
		end := min(start+batchSize, len(operations))

		err := c.applyBatch(ctx, operations[start:end], results[start:end])
		if err != nil {
			return results, err
		}
	}

	return results, nil
}

func (c *Client) applyBatch(ctx context.Context, operations []Operation, results []Result) error {
	pending := make([]int, len(operations))
	for i := range operations {
		pending[i] = i
	}

	for attempt := 1; ; attempt++ {
		batch := make([]Operation, len(pending))
		for i, index := range pending {
			batch[i] = operations[index]
		}

		batchResults, err := c.send(ctx, batch)
		if err != nil {
			return err
		}

		again := []int{}

		for i, index := range pending {
			results[index] = batchResults[i]

			if batchResults[i].temporary() {
				again = append(again, index)
			}
		}

		if len(again) == 0 || attempt == maxAttempts {
			return nil
		}

		pending = again

		err = c.wait(ctx, attempt)
		if err != nil {
			return err
		}
	}
}

// send sends one batch request.
func (c *Client) send(ctx context.Context, operations []Operation) ([]Result, error) {
	body, err := xml.Marshal(batchFeed(operations))
	if err != nil {
		return nil, fmt.Errorf("encoding the changes: %w", err)
	}

	response, err := c.do(ctx, http.MethodPost, c.feedURL("batch"), append([]byte(xml.Header), body...))
	if err != nil {
		return nil, fmt.Errorf("sending the changes: %w", err)
	}

	feed := feedIn{}

	err = xml.Unmarshal(response, &feed)
	if err != nil {
		return nil, fmt.Errorf("decoding the results: %w", err)
	}

	results := make([]Result, len(operations))

	for _, entry := range feed.Entries {
		index, err := strconv.Atoi(entry.BatchID)
		if err != nil || index < 0 || index >= len(results) {
			continue
		}

		results[index] = Result{Code: entry.Status.Code}
	}

	return results, nil
}

// pages calls the function for each page of shared contacts.
func (c *Client) pages(ctx context.Context, page func(body []byte, feed feedIn) error) error {
	next := c.feedURL()
	next.RawQuery = url.Values{"max-results": {strconv.Itoa(pageSize)}}.Encode()

	for next != nil {
		body, err := c.do(ctx, http.MethodGet, next, nil)
		if err != nil {
			return fmt.Errorf("reading shared contacts: %w", err)
		}

		feed := feedIn{}

		err = xml.Unmarshal(body, &feed)
		if err != nil {
			return fmt.Errorf("decoding shared contacts: %w", err)
		}

		err = page(body, feed)
		if err != nil {
			return err
		}

		next, err = c.nextPage(feed)
		if err != nil {
			return err
		}
	}

	return nil
}

// nextPage returns the address of the next page, or nil after the last.
//
// It only uses the path and the query of the link. The credentials can
// then never go to another host or over plain HTTP.
func (c *Client) nextPage(feed feedIn) (*url.URL, error) {
	for _, link := range feed.Links {
		if link.Rel != "next" {
			continue
		}

		parsed, err := url.Parse(link.Href)
		if err != nil {
			return nil, fmt.Errorf("parsing the link to the next page: %w", err)
		}

		next := *c.base
		next.Path = parsed.Path
		next.RawPath = parsed.RawPath
		next.RawQuery = parsed.RawQuery

		return &next, nil
	}

	return nil, nil //nolint:nilnil // There is no next page, and that is not an error.
}

func (c *Client) feedURL(elements ...string) *url.URL {
	//nolint:gosec // The domain is escaped, and the user of the tool sets it.
	return c.base.JoinPath(append([]string{"m8", "feeds", "contacts", url.PathEscape(c.domain), "full"}, elements...)...)
}

// do sends a request and returns the body. It tries again if the error
// is temporary.
func (c *Client) do(ctx context.Context, method string, address *url.URL, body []byte) ([]byte, error) {
	for attempt := 1; ; attempt++ {
		response, again, err := c.once(ctx, method, address, body)
		if err == nil {
			return response, nil
		}

		if !again || attempt == maxAttempts {
			return nil, err
		}

		waitErr := c.wait(ctx, attempt)
		if waitErr != nil {
			return nil, errors.Join(err, waitErr)
		}
	}
}

// once sends a request once. It reports if it makes sense to try again.
func (c *Client) once(ctx context.Context, method string, address *url.URL, body []byte) ([]byte, bool, error) {
	request, err := http.NewRequestWithContext(ctx, method, address.String(), bytes.NewReader(body))
	if err != nil {
		return nil, false, fmt.Errorf("creating the request: %w", err)
	}

	request.Header.Set("Gdata-Version", "3.0")

	if method == http.MethodPost {
		request.Header.Set("Content-Type", "application/atom+xml; charset=utf-8")
	}

	response, err := c.http.Do(request)
	if err != nil {
		return nil, ctx.Err() == nil && !loginRefused(err), fmt.Errorf("calling Google: %w", err)
	}

	// This never happens, but NilAway cannot know that.
	if response == nil {
		return nil, false, ErrResponse
	}

	defer func() { _ = response.Body.Close() }()

	content, err := io.ReadAll(response.Body)
	if err != nil {
		return nil, true, fmt.Errorf("reading the response: %w", err)
	}

	if response.StatusCode != http.StatusOK {
		err = fmt.Errorf("%w: %s", ErrResponse, response.Status)

		// The answer to a change can repeat personal data from the request,
		// and the error goes in the log.
		if method == http.MethodGet {
			err = fmt.Errorf("%w: %s", err, content[:min(len(content), maxErrorBody)])
		}

		return nil, temporary(response.StatusCode), err
	}

	return content, false, nil
}

// wait waits before the next attempt.
func (c *Client) wait(ctx context.Context, attempt int) error {
	timer := time.NewTimer(c.RetryDelay << (attempt - 1))
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return fmt.Errorf("waiting to try again: %w", ctx.Err())
	case <-timer.C:
		return nil
	}
}

// loginRefused reports if Google refused to give us a token. It makes no
// sense to try that again.
func loginRefused(err error) bool {
	refused, ok := errors.AsType[*oauth2.RetrieveError](err)

	return ok && (refused.Response == nil || !temporary(refused.Response.StatusCode))
}

func temporary(code int) bool {
	return code == http.StatusTooManyRequests || code >= http.StatusInternalServerError
}

// withoutDeclaration removes the XML declaration, because a document can
// only have one.
func withoutDeclaration(body []byte) []byte {
	body = bytes.TrimSpace(bytes.TrimPrefix(body, []byte("\ufeff")))

	if bytes.HasPrefix(body, []byte("<?xml")) {
		_, rest, found := bytes.Cut(body, []byte("?>"))
		if found {
			return bytes.TrimSpace(rest)
		}
	}

	return body
}
