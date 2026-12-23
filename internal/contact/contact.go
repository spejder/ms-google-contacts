// Package contact holds the neutral contact type that Medlemsservice
// is read into and Google is written from.
package contact

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
)

const (
	// formatVersion is part of the checksum. Increase it when the same
	// contact must be written to Google in a new way.
	formatVersion = 2

	// maxSize is the number of bytes of data we allow in a contact.
	// Google allows 2 KB. The rest is room for the hidden properties.
	maxSize = 1800

	// hashLength is the number of characters we keep of the checksum.
	hashLength = 32
)

// MemberNumberLabel is the label of the member number in Google. It is in
// Danish, like the rest of the data in Medlemsservice.
const MemberNumberLabel = "Medlemsnummer"

// Relation is a relation to another person.
type Relation struct {
	// Label tells what the relation is, for example "Barn af". It is empty
	// if we do not know which part of the name is the label.
	Label string
	Name  string
}

// Function is a function that a person has in a unit.
type Function struct {
	// Name is the name of the function, for example "Afdelingsleder". After
	// Merge it can be several names, separated by commas.
	Name string
	Unit string
}

// Contact is a person from Medlemsservice.
type Contact struct {
	// PartnerID identifies the person in Medlemsservice.
	PartnerID int64
	// ProfileID identifies the profile. A person can have several.
	ProfileID int64 `json:"-"`

	GivenName     string
	FamilyName    string
	ScoutName     string
	MemberNumber  string
	Organizations []string
	Email         string
	Mobile        string
	Phone         string
	Street        string
	PostalCode    string
	City          string
	// Birthday is formatted as YYYY-MM-DD.
	Birthday  string
	Relations []Relation
	// Functions is not in the checksum if it is empty. A contact without
	// functions is then the same as before the tool had functions.
	Functions []Function `json:"functions,omitempty"`
}

// FullName is the given name and the family name.
func (c Contact) FullName() string {
	return strings.TrimSpace(c.GivenName + " " + c.FamilyName)
}

// FormattedAddress is the postal address as written on a letter.
func (c Contact) FormattedAddress() string {
	lines := []string{}

	for _, line := range []string{c.Street, strings.TrimSpace(c.PostalCode + " " + c.City)} {
		if line != "" {
			lines = append(lines, line)
		}
	}

	return strings.Join(lines, "\n")
}

// Notes is the relations without a label, because a relation in Google must
// have one.
func (c Contact) Notes() string {
	lines := []string{}

	for _, relation := range c.Relations {
		if relation.Label == "" {
			lines = append(lines, relation.Name)
		}
	}

	return strings.Join(lines, "\n")
}

// Hash is a checksum of the content of the contact.
func (c Contact) Hash() string {
	// A struct of strings, numbers and slices of them always encodes.
	data, _ := json.Marshal(c) //nolint:errchkjson,musttag

	sum := sha256.Sum256(append([]byte(strconv.Itoa(formatVersion)+":"), data...))

	return hex.EncodeToString(sum[:])[:hashLength]
}

// Fit removes relations, then organizations and then functions, from the end
// until the contact is small enough for Google. It reports if it removed
// anything.
func (c Contact) Fit() (Contact, bool) {
	shortened := false

	for c.size() > maxSize {
		switch {
		case len(c.Relations) > 0:
			c.Relations = c.Relations[:len(c.Relations)-1]
		case len(c.Organizations) > 1:
			c.Organizations = c.Organizations[:len(c.Organizations)-1]
		case len(c.Functions) > 0:
			c.Functions = c.Functions[:len(c.Functions)-1]
		default:
			return c, shortened
		}

		shortened = true
	}

	return c, shortened
}

// size is the number of bytes of data in the contact. Names and the
// address count twice, because Google also gets them formatted.
func (c Contact) size() int {
	size := 0

	for _, value := range append([]string{
		c.GivenName, c.FamilyName, c.FullName(), c.FullName(), c.ScoutName,
		c.Email, c.Mobile, c.Phone,
		c.Street, c.PostalCode, c.City, c.FormattedAddress(),
		c.Birthday, MemberNumberLabel, c.MemberNumber,
	}, c.Organizations...) {
		size += len(value)
	}

	// The extra byte is the line break in the notes.
	for _, relation := range c.Relations {
		size += len(relation.Label) + len(relation.Name) + 1
	}

	for _, function := range c.Functions {
		size += len(function.Name) + len(function.Unit)
	}

	return size
}

// Merge returns one contact per person, ordered by partner ID.
//
// A person can have several profiles. The profile with the lowest ID
// wins, and the contact gets the organizations and the functions of all the
// profiles. Functions in the same unit become one, see joinFunctions.
func Merge(contacts []Contact) []Contact {
	sorted := slices.Clone(contacts)
	slices.SortFunc(sorted, func(a, b Contact) int {
		return cmp.Or(cmp.Compare(a.PartnerID, b.PartnerID), cmp.Compare(a.ProfileID, b.ProfileID))
	})

	merged := []Contact{}

	for _, c := range sorted {
		last := len(merged) - 1

		if last < 0 || merged[last].PartnerID != c.PartnerID {
			c.Organizations = slices.Clone(c.Organizations)
			c.Functions = slices.Clone(c.Functions)
			merged = append(merged, c)

			continue
		}

		merged[last].Organizations = appendMissing(merged[last].Organizations, c.Organizations)
		merged[last].Functions = appendMissing(merged[last].Functions, c.Functions)
	}

	for i := range merged {
		merged[i].Functions = joinFunctions(merged[i].Functions)
	}

	return merged
}

// joinFunctions makes one function per unit. If the person has several
// functions in the unit, the name has all of them, separated by commas.
//
// The unit is the value of a custom field in Google. The Contacts app on
// Android shows only one of the custom fields with the same value, even if
// the labels are different.
func joinFunctions(functions []Function) []Function {
	joined := make([]Function, 0, len(functions))

	for _, function := range functions {
		i := slices.IndexFunc(joined, func(other Function) bool { return other.Unit == function.Unit })
		if i < 0 {
			joined = append(joined, function)

			continue
		}

		joined[i].Name += ", " + function.Name
	}

	return joined
}

// appendMissing appends the values that are not in the list already.
func appendMissing[T comparable](list, values []T) []T {
	for _, value := range values {
		if !slices.Contains(list, value) {
			list = append(list, value)
		}
	}

	return list
}
