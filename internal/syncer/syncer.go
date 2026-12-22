// Package syncer finds and makes the changes that are necessary for the
// shared contacts in Google to match the wanted contacts.
package syncer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"

	"github.com/spejder/ms-google-contacts/internal/contact"
	"github.com/spejder/ms-google-contacts/internal/sharedcontacts"
)

const percent = 100

var (
	// ErrSafetyStop is returned when the changes look like a mistake.
	ErrSafetyStop = errors.New("safety stop")

	// ErrIncomplete is returned when Google refused some of the changes.
	ErrIncomplete = errors.New("some contacts failed")
)

// Applier makes changes to the shared contacts.
type Applier interface {
	Apply(ctx context.Context, operations []sharedcontacts.Operation) ([]sharedcontacts.Result, error)
}

// Plan is the changes that are necessary.
type Plan struct {
	// Operations has the creates and updates first and the deletes last.
	Operations []sharedcontacts.Operation
	Creates    int
	Updates    int
	Deletes    int
	Unchanged  int

	// lost is the number of deletes that are not only an extra contact of
	// a wanted person.
	lost int
}

// NewPlan compares the wanted contacts with the existing entries. It
// deletes all entries that do not match a wanted contact.
func NewPlan(wanted []contact.Contact, existing []sharedcontacts.Entry) Plan {
	plan := Plan{}
	byPartner := make(map[int64]sharedcontacts.Entry, len(existing))
	isWanted := make(map[int64]bool, len(wanted))

	for _, entry := range existing {
		// If a person has several contacts, keep the first.
		if _, duplicate := byPartner[entry.PartnerID]; !duplicate {
			byPartner[entry.PartnerID] = entry
		}
	}

	for _, c := range wanted {
		isWanted[c.PartnerID] = true

		entry, found := byPartner[c.PartnerID]

		switch {
		case !found:
			plan.Creates++
			plan.Operations = append(plan.Operations,
				sharedcontacts.Operation{Kind: sharedcontacts.Create, Contact: c})
		case entry.Hash != c.Hash():
			plan.Updates++
			plan.Operations = append(plan.Operations,
				sharedcontacts.Operation{Kind: sharedcontacts.Update, Contact: c, Entry: entry})
		default:
			plan.Unchanged++
		}
	}

	for _, entry := range existing {
		switch {
		case !isWanted[entry.PartnerID]:
			plan.lost++
		case byPartner[entry.PartnerID].ID == entry.ID:
			continue
		}

		plan.Deletes++
		plan.Operations = append(plan.Operations,
			sharedcontacts.Operation{Kind: sharedcontacts.Delete, Entry: entry})
	}

	return plan
}

// Check returns ErrSafetyStop if the plan looks like a mistake.
//
// Duplicates do not count. An earlier run can make many of them, if Google
// did the work but the answer was lost.
func (p Plan) Check(maxDeletePercent int) error {
	kept := p.Updates + p.Unchanged

	if p.Creates+kept == 0 {
		return fmt.Errorf("%w: Medlemsservice returned no people", ErrSafetyStop)
	}

	existing := kept + p.lost

	if p.lost*percent > maxDeletePercent*existing {
		return fmt.Errorf("%w: %d of the %d contacts in Google would be deleted, and the limit is %d percent",
			ErrSafetyStop, p.lost, existing, maxDeletePercent)
	}

	return nil
}

// Print writes the changes for a person to read. It contains names.
func (p Plan) Print(w io.Writer) error {
	for _, operation := range p.Operations {
		name := operation.Contact.FullName()
		if operation.Kind == sharedcontacts.Delete {
			name = operation.Entry.Name
		}

		_, err := fmt.Fprintf(w, "%s\t%d\t%s\n", operation.Kind, operation.PartnerID(), name)
		if err != nil {
			return fmt.Errorf("printing the changes: %w", err)
		}
	}

	return nil
}

// Apply makes the changes. It returns ErrIncomplete if Google refused
// some of them.
func (p Plan) Apply(ctx context.Context, applier Applier, logger *slog.Logger) error {
	results, err := applier.Apply(ctx, p.Operations)
	if err != nil {
		return fmt.Errorf("changing the shared contacts: %w", err)
	}

	failed := 0

	for i, result := range results {
		// Deleting a contact that is already gone is not a problem.
		gone := p.Operations[i].Kind == sharedcontacts.Delete && result.Gone()

		if result.OK() || gone {
			continue
		}

		failed++

		logger.Error("Unable to change a contact",
			"operation", p.Operations[i].Kind,
			"partner_id", p.Operations[i].PartnerID(),
			"google_id", p.Operations[i].Entry.ID,
			"code", result.Code,
			"reason", result.Reason())
	}

	if failed > 0 {
		return fmt.Errorf("%w: %d of %d changes", ErrIncomplete, failed, len(p.Operations))
	}

	return nil
}
