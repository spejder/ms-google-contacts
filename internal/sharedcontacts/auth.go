package sharedcontacts

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
)

// requestTimeout is the maximum time for one request.
const requestTimeout = 2 * time.Minute

// NewHTTPClient returns an HTTP client that logs in with the key of a
// service account and acts as the subject. The subject must be an
// administrator of the domain.
func NewHTTPClient(ctx context.Context, keyFile, subject string) (*http.Client, error) {
	key, err := os.ReadFile(keyFile)
	if err != nil {
		return nil, fmt.Errorf("reading the service account key: %w", err)
	}

	config, err := google.JWTConfigFromJSON(key, Scope)
	if err != nil {
		return nil, fmt.Errorf("parsing the service account key: %w", err)
	}

	config.Subject = subject

	// This client gets the tokens. The client that we return uses them.
	ctx = context.WithValue(ctx, oauth2.HTTPClient, &http.Client{Timeout: requestTimeout})

	client := config.Client(ctx)
	client.Timeout = requestTimeout

	return client, nil
}
