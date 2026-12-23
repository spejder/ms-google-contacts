package contact_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/spejder/ms-google-contacts/internal/contact"
)

const (
	group = "Test Gruppe"
	label = "Barn af"
)

func relation() contact.Relation {
	return contact.Relation{Label: label, Name: "Mor Klump"}
}

func leader(unit string) contact.Function {
	return contact.Function{Name: "Afdelingsleder", Unit: unit}
}

func example() contact.Contact {
	return contact.Contact{
		PartnerID:     7,
		ProfileID:     70,
		GivenName:     "Rasmus",
		FamilyName:    "Klump",
		ScoutName:     "Bjørn",
		MemberNumber:  "123",
		Organizations: []string{group},
		Email:         "rasmus@example.com",
		Mobile:        "+4512345678",
		Phone:         "+4587654321",
		Street:        "Skovvej 1",
		PostalCode:    "1234",
		City:          "Skovby",
		Birthday:      "2010-02-03",
		Relations:     []contact.Relation{relation()},
	}
}

func TestFormatting(t *testing.T) {
	t.Parallel()

	c := example()

	withoutLabel := example()
	withoutLabel.Relations = append(withoutLabel.Relations,
		contact.Relation{Name: "Mor Klump er barnets mor"}, contact.Relation{Name: "En til"})

	for name, tc := range map[string]struct{ got, want string }{
		"full name":     {c.FullName(), "Rasmus Klump"},
		"address":       {c.FormattedAddress(), "Skovvej 1\n1234 Skovby"},
		"notes":         {withoutLabel.Notes(), "Mor Klump er barnets mor\nEn til"},
		"no notes":      {c.Notes(), ""},
		"empty address": {contact.Contact{}.FormattedAddress(), ""},
		"empty notes":   {contact.Contact{}.Notes(), ""},
	} {
		if tc.got != tc.want {
			t.Errorf("%s: got %q, want %q", name, tc.got, tc.want)
		}
	}
}

func TestHash(t *testing.T) {
	t.Parallel()

	same := example()
	same.ProfileID = 71

	if example().Hash() != same.Hash() {
		t.Error("the profile ID must not change the checksum")
	}

	changed := example()
	changed.Relations = []contact.Relation{{Label: label, Name: "Far Klump"}}

	if example().Hash() == changed.Hash() {
		t.Error("a changed relation must change the checksum")
	}

	withFunction := example()
	withFunction.Functions = []contact.Function{leader("Mini")}

	if example().Hash() == withFunction.Hash() {
		t.Error("a new function must change the checksum")
	}

	// This is the checksum from before the tool had functions. If it changes,
	// the next run updates all contacts.
	if got := example().Hash(); got != "4be4d2bb2248755242e225d7b04fd304" {
		t.Errorf("the checksum of a contact without functions changed to %q", got)
	}
}

func TestMerge(t *testing.T) {
	t.Parallel()

	second := example()
	second.ProfileID = 71
	second.Email = "other@example.com"
	second.Organizations = []string{group, "Test Korps"}
	second.Functions = []contact.Function{leader("Mini"), leader("Junior")}

	first := example()
	first.Functions = []contact.Function{leader("Mini")}

	other := contact.Contact{PartnerID: 3, GivenName: "Pingo"}

	input := []contact.Contact{second, first, other}
	merged := contact.Merge(input)

	if len(merged) != 2 || merged[0].PartnerID != 3 || merged[1].PartnerID != 7 {
		t.Fatalf("unexpected contacts: %+v", merged)
	}

	if merged[1].Email != "rasmus@example.com" {
		t.Errorf("the lowest profile ID must win, got %q", merged[1].Email)
	}

	if got := strings.Join(merged[1].Organizations, ","); got != "Test Gruppe,Test Korps" {
		t.Errorf("unexpected organizations: %q", got)
	}

	if got := merged[1].Functions; !slices.Equal(got, second.Functions) {
		t.Errorf("unexpected functions: %+v", got)
	}

	if len(input[1].Organizations) != 1 || len(input[1].Functions) != 1 {
		t.Error("the input must not change")
	}
}

func TestMergeJoinsFunctions(t *testing.T) {
	t.Parallel()

	first := example()
	first.Functions = []contact.Function{
		{Name: "Bestyrelsesmedlem", Unit: group}, leader("Mini"), {Name: "Gruppeleder", Unit: group},
	}

	second := example()
	second.ProfileID = 71
	second.Functions = []contact.Function{
		{Name: "Gruppeleder", Unit: group}, {Name: "Leder i Bestyrelsen", Unit: group},
	}

	merged := contact.Merge([]contact.Contact{first, second})
	want := []contact.Function{
		{Name: "Bestyrelsesmedlem, Gruppeleder, Leder i Bestyrelsen", Unit: group}, leader("Mini"),
	}

	if len(merged) != 1 || !slices.Equal(merged[0].Functions, want) {
		t.Errorf("unexpected functions: %+v", merged)
	}

	if first.Functions[0].Name != "Bestyrelsesmedlem" {
		t.Error("the input must not change")
	}
}

func TestFit(t *testing.T) {
	t.Parallel()

	small, shortened := example().Fit()
	if shortened || len(small.Relations) != 1 {
		t.Error("a small contact must not change")
	}

	large := example()
	for range 100 {
		large.Relations = append(large.Relations, contact.Relation{Label: label, Name: strings.Repeat("æ", 20)})
	}

	fitted, shortened := large.Fit()

	size := 0
	for _, relation := range fitted.Relations {
		size += len(relation.Label) + len(relation.Name)
	}

	if !shortened || size > 1800 {
		t.Errorf("the relations are still %d bytes", size)
	}

	if len(fitted.Relations) == 0 || fitted.Relations[0] != relation() {
		t.Error("the first relations must stay")
	}

	if len(large.Relations) != 101 {
		t.Error("the input must not change")
	}
}

func TestFitFunctions(t *testing.T) {
	t.Parallel()

	large := example()
	for range 100 {
		large.Functions = append(large.Functions, leader("Mini"))
	}

	fitted, shortened := large.Fit()

	left := len(fitted.Functions)
	if !shortened || len(fitted.Relations) != 0 || left == 0 || left*len("AfdelingslederMini") > 1800 {
		t.Errorf("%d relations and %d functions are left", len(fitted.Relations), left)
	}
}

func TestWithout(t *testing.T) {
	t.Parallel()

	full := example()
	full.Functions = []contact.Function{leader("Mini")}

	bare := full.Without(contact.Fields())

	want := contact.Contact{PartnerID: 7, ProfileID: 70, GivenName: "Rasmus", FamilyName: "Klump"}
	if bare.Hash() != want.Hash() {
		t.Errorf("fields are left: %+v", bare)
	}
}

func TestParseFields(t *testing.T) {
	t.Parallel()

	fields, err := contact.ParseFields([]string{" birthday", "", "relations"})
	if err != nil || len(fields) != 2 {
		t.Errorf("got %v, %v", fields, err)
	}

	_, err = contact.ParseFields([]string{"shoe-size"})
	if err == nil {
		t.Error("an unknown field must fail")
	}
}
