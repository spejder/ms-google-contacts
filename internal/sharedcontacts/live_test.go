//go:build live

package sharedcontacts_test

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"arnested.dk/go/dockersecrets"
	"github.com/spejder/ms-google-contacts/internal/contact"
	"github.com/spejder/ms-google-contacts/internal/sharedcontacts"
)

// Medlemsservice never uses negative IDs, so these are always ours.
const (
	liveChildID  = -1
	liveParentID = -2

	liveNote = "Testklump har en note"
)

// TestLive creates, updates and deletes two made-up contacts in the real
// domain. It never touches other contacts. See CONTRIBUTING.md.
//
//nolint:cyclop,funlen
func TestLive(t *testing.T) {
	t.Parallel()

	key, err := os.ReadFile(os.Getenv("GOOGLE_SERVICE_ACCOUNT_FILE")) //nolint:gosec // The test chooses the file.
	if err != nil {
		t.Fatal(err)
	}

	httpClient, err := sharedcontacts.NewHTTPClient(t.Context(),
		dockersecrets.New(string(key)), os.Getenv("GOOGLE_SUBJECT"))
	if err != nil {
		t.Fatal(err)
	}

	c, err := sharedcontacts.New(httpClient, sharedcontacts.DefaultURL, os.Getenv("GOOGLE_DOMAIN"))
	if err != nil {
		t.Fatal(err)
	}

	// Remove what an earlier run left.
	deleteLive(t, c)

	child := fullContact()
	child.PartnerID = liveChildID
	child.FamilyName = "Testklump"
	child.Relations = []contact.Relation{
		{Label: "Barn af", Name: "Mor Testklump"}, {Name: liveNote},
	}

	child.Functions = []contact.Function{
		{Name: leader, Unit: "Testklump Junior"}, {Name: leader, Unit: "Testklump Mini"},
	}

	// The parent has the same email address as the child.
	parent := contact.Contact{
		PartnerID: liveParentID, GivenName: "Mor", FamilyName: "Testklump", Email: child.Email,
	}

	applyLive(t, c, []sharedcontacts.Operation{
		{Kind: sharedcontacts.Create, Contact: child},
		{Kind: sharedcontacts.Create, Contact: parent},
	})

	entries := listLive(t, c)
	if len(entries) != 2 {
		t.Fatalf("got %d contacts after the create, want 2", len(entries))
	}

	makeSure(t, c, liveNote, true)

	// Google must keep two fields with the same label.
	for _, function := range child.Functions {
		makeSure(t, c, function.Unit, true)
	}

	child.City = "Ny Skovby"
	child.Relations = child.Relations[:1]

	for _, entry := range entries {
		t.Logf("created %s, has an ETag: %v", entry.ID, entry.ETag != "")

		if entry.PartnerID == liveChildID {
			applyLive(t, c, []sharedcontacts.Operation{{Kind: sharedcontacts.Update, Contact: child, Entry: entry}})
		}
	}

	updated := false
	for _, entry := range listLive(t, c) {
		updated = updated || entry.Hash == child.Hash()
	}

	if !updated {
		t.Error("the update did not change the contact")
	}

	makeSure(t, c, liveNote, false)
	makeSure(t, c, ">Mor Testklump</gContact:relation>", true)

	if os.Getenv("LIVE_KEEP") != "" {
		t.Log("the two contacts stay in the domain, run the test again without LIVE_KEEP to delete them")

		return
	}

	deleteLive(t, c)

	if left := listLive(t, c); len(left) != 0 {
		t.Errorf("%d contacts are left after the delete", len(left))
	}
}

// makeSure reads all shared contacts, but it never logs them, because they
// are personal data.
func makeSure(t *testing.T, c *sharedcontacts.Client, text string, want bool) {
	t.Helper()

	backup := &bytes.Buffer{}

	err := c.Export(t.Context(), backup)
	if err != nil {
		t.Fatal(err)
	}

	if strings.Contains(backup.String(), text) != want {
		t.Errorf("is %q in Google: %v, want %v", text, !want, want)
	}
}

func listLive(t *testing.T, c *sharedcontacts.Client) []sharedcontacts.Entry {
	t.Helper()

	entries, err := c.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	live := []sharedcontacts.Entry{}

	for _, entry := range entries {
		if entry.PartnerID < 0 {
			live = append(live, entry)
		}
	}

	return live
}

func deleteLive(t *testing.T, c *sharedcontacts.Client) {
	t.Helper()

	entries := listLive(t, c)

	operations := make([]sharedcontacts.Operation, 0, len(entries))
	for _, entry := range entries {
		operations = append(operations, sharedcontacts.Operation{Kind: sharedcontacts.Delete, Entry: entry})
	}

	applyLive(t, c, operations)
}

func applyLive(t *testing.T, c *sharedcontacts.Client, operations []sharedcontacts.Operation) {
	t.Helper()

	results, err := c.Apply(t.Context(), operations)
	if err != nil {
		t.Fatal(err)
	}

	for i, operation := range operations {
		if !results[i].OK() {
			t.Fatalf("%s failed: %+v", operation.Kind, results[i])
		}
	}
}
