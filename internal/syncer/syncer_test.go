package syncer_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/spejder/ms-google-contacts/internal/contact"
	"github.com/spejder/ms-google-contacts/internal/sharedcontacts"
	"github.com/spejder/ms-google-contacts/internal/syncer"
)

func person(id int64, name string) contact.Contact {
	return contact.Contact{PartnerID: id, GivenName: name}
}

func entry(id string, c contact.Contact) sharedcontacts.Entry {
	return sharedcontacts.Entry{ID: id, Name: "old " + c.GivenName, PartnerID: c.PartnerID, Hash: c.Hash()}
}

func mixedPlan() syncer.Plan {
	return syncer.NewPlan(
		[]contact.Contact{person(1, "Same"), person(2, "Changed"), person(3, "New")},
		[]sharedcontacts.Entry{
			entry("a", person(1, "Same")),
			entry("b", person(2, "Before")),
			entry("c", person(4, "Left")),
			entry("d", person(1, "Same")),
			{ID: "e", Name: "Foreign"},
		},
	)
}

func TestNewPlan(t *testing.T) {
	t.Parallel()

	plan := mixedPlan()

	if plan.Creates != 1 || plan.Updates != 1 || plan.Deletes != 3 || plan.Unchanged != 1 {
		t.Errorf("unexpected counts: %+v", plan)
	}

	output := &bytes.Buffer{}

	err := plan.Print(output)
	if err != nil {
		t.Fatal(err)
	}

	want := strings.Join([]string{
		"update\t2\tChanged",
		"create\t3\tNew",
		"delete\t4\told Left",
		"delete\t1\told Same",
		"delete\t0\tForeign",
		"",
	}, "\n")
	if output.String() != want {
		t.Errorf("got\n%s\nwant\n%s", output, want)
	}

	if plan.Operations[3].Entry.ID != "d" {
		t.Error("the first of two duplicates must stay")
	}
}

func TestCheck(t *testing.T) {
	t.Parallel()

	existing := make([]sharedcontacts.Entry, 0, 10)
	for i := range int64(10) {
		existing = append(existing, entry(strconv.FormatInt(i, 10), person(i+1, "Name")))
	}

	wanted := func(count int64) []contact.Contact {
		contacts := make([]contact.Contact, 0, count)
		for i := range count {
			contacts = append(contacts, person(i+1, "Name"))
		}

		return contacts
	}

	// An earlier run made an extra contact for 5 of the 10 people.
	duplicates := slices.Clone(existing)
	for i := range int64(5) {
		duplicates = append(duplicates, entry("extra"+strconv.FormatInt(i, 10), person(i+1, "Name")))
	}

	for name, tc := range map[string]struct {
		plan  syncer.Plan
		limit int
		stop  bool
	}{
		"no people, and no limit": {syncer.NewPlan(nil, existing), 100, true},
		"no people, no contacts":  {syncer.NewPlan(nil, nil), 100, true},
		"at the limit":            {syncer.NewPlan(wanted(8), existing), 20, false},
		"over the limit":          {syncer.NewPlan(wanted(7), existing), 20, true},
		"over, but allowed":       {syncer.NewPlan(wanted(1), existing), 100, false},
		"only duplicates":         {syncer.NewPlan(wanted(10), duplicates), 20, false},
		"at, with duplicates":     {syncer.NewPlan(wanted(8), duplicates), 20, false},
		"over, with duplicates":   {syncer.NewPlan(wanted(7), duplicates), 20, true},
		"first run":               {syncer.NewPlan(wanted(5), nil), 20, false},
	} {
		if got := errors.Is(tc.plan.Check(tc.limit), syncer.ErrSafetyStop); got != tc.stop {
			t.Errorf("%s: got stop %v, want %v", name, got, tc.stop)
		}
	}
}

type fakeApplier []sharedcontacts.Result

func (f fakeApplier) Apply(context.Context, []sharedcontacts.Operation) ([]sharedcontacts.Result, error) {
	return f, nil
}

func TestApply(t *testing.T) {
	t.Parallel()

	logs := &bytes.Buffer{}
	logger := slog.New(slog.NewTextHandler(logs, nil))

	results := fakeApplier{{Code: 200}, {Code: 201}, {Code: 404}, {Code: 200}, {Code: 200}}

	err := mixedPlan().Apply(t.Context(), results, logger)
	if err != nil {
		t.Errorf("unexpected error: %v", err)
	}

	results = fakeApplier{{Code: 412}, {Code: 201}, {Code: 200}, {Code: 200}, {Code: 403}}

	err = mixedPlan().Apply(t.Context(), results, logger)
	if !errors.Is(err, syncer.ErrIncomplete) {
		t.Errorf("got %v, want ErrIncomplete", err)
	}

	if !strings.Contains(logs.String(), "partner_id=2") || strings.Contains(logs.String(), "Changed") {
		t.Errorf("the log must have IDs and no names:\n%s", logs)
	}
}
