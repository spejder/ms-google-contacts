package sharedcontacts

import (
	"cmp"
	"encoding/xml"
	"strconv"

	"github.com/spejder/ms-google-contacts/internal/contact"
)

const (
	nsAtom    = "http://www.w3.org/2005/Atom"
	nsBatch   = "http://schemas.google.com/gdata/batch"
	nsContact = "http://schemas.google.com/contact/2008"
	nsData    = "http://schemas.google.com/g/2005"

	relHome   = nsData + "#home"
	relMobile = nsData + "#mobile"
	relWork   = nsData + "#work"

	propertyPartnerID = "ms-partner-id"
	propertyHash      = "ms-hash"
)

// The types below are written to Google. The Go XML encoder does not let
// us choose namespace prefixes, so the prefixes are part of the names.

type feedOut struct {
	XMLName      xml.Name    `xml:"feed"`
	Xmlns        string      `xml:"xmlns,attr"`
	XmlnsBatch   string      `xml:"xmlns:batch,attr"`
	XmlnsContact string      `xml:"xmlns:gContact,attr"`
	XmlnsData    string      `xml:"xmlns:gd,attr"`
	Category     categoryOut `xml:"category"`
	Entries      []entryOut  `xml:"entry"`
}

type entryOut struct {
	ETag         string            `xml:"gd:etag,attr,omitempty"`
	BatchID      string            `xml:"batch:id"`
	Operation    operationOut      `xml:"batch:operation"`
	ID           string            `xml:"id,omitempty"`
	Category     categoryOut       `xml:"category"`
	Name         *nameOut          `xml:"gd:name"`
	Nickname     string            `xml:"gContact:nickname,omitempty"`
	Birthday     *birthdayOut      `xml:"gContact:birthday"`
	Relations    []relationOut     `xml:"gContact:relation"`
	UserDefined  []userDefinedOut  `xml:"gContact:userDefinedField"`
	Content      *contentOut       `xml:"content"`
	Emails       []emailOut        `xml:"gd:email"`
	Phones       []phoneOut        `xml:"gd:phoneNumber"`
	Address      *addressOut       `xml:"gd:structuredPostalAddress"`
	Organization []organizationOut `xml:"gd:organization"`
	Properties   []propertyOut     `xml:"gd:extendedProperty"`
}

type operationOut struct {
	Type string `xml:"type,attr"`
}

type categoryOut struct {
	Scheme string `xml:"scheme,attr"`
	Term   string `xml:"term,attr"`
}

type nameOut struct {
	GivenName  string `xml:"gd:givenName,omitempty"`
	FamilyName string `xml:"gd:familyName,omitempty"`
	FullName   string `xml:"gd:fullName,omitempty"`
}

type birthdayOut struct {
	When string `xml:"when,attr"`
}

type relationOut struct {
	Label string `xml:"label,attr"`
	Name  string `xml:",chardata"`
}

type userDefinedOut struct {
	Key   string `xml:"key,attr"`
	Value string `xml:"value,attr"`
}

type contentOut struct {
	Type string `xml:"type,attr"`
	Text string `xml:",chardata"`
}

type emailOut struct {
	Rel         string `xml:"rel,attr"`
	Primary     bool   `xml:"primary,attr"`
	Address     string `xml:"address,attr"`
	DisplayName string `xml:"displayName,attr,omitempty"`
}

type phoneOut struct {
	Rel     string `xml:"rel,attr"`
	Primary bool   `xml:"primary,attr,omitempty"`
	Number  string `xml:",chardata"`
}

type addressOut struct {
	Rel       string `xml:"rel,attr"`
	Primary   bool   `xml:"primary,attr"`
	Street    string `xml:"gd:street,omitempty"`
	PostCode  string `xml:"gd:postcode,omitempty"`
	City      string `xml:"gd:city,omitempty"`
	Formatted string `xml:"gd:formattedAddress"`
}

type organizationOut struct {
	Rel     string `xml:"rel,attr"`
	Primary bool   `xml:"primary,attr,omitempty"`
	Name    string `xml:"gd:orgName"`
}

type propertyOut struct {
	Name  string `xml:"name,attr"`
	Value string `xml:"value,attr"`
}

// The types below are read from Google.

type feedIn struct {
	XMLName xml.Name  `xml:"http://www.w3.org/2005/Atom feed"`
	Links   []linkIn  `xml:"http://www.w3.org/2005/Atom link"`
	Entries []entryIn `xml:"http://www.w3.org/2005/Atom entry"`
}

type linkIn struct {
	Rel  string `xml:"rel,attr"`
	Href string `xml:"href,attr"`
}

type entryIn struct {
	ETag     string `xml:"http://schemas.google.com/g/2005 etag,attr"`
	ID       string `xml:"http://www.w3.org/2005/Atom id"`
	Title    string `xml:"http://www.w3.org/2005/Atom title"`
	FullName string `xml:"http://schemas.google.com/g/2005 name>fullName"`
	Emails   []struct {
		Address string `xml:"address,attr"`
	} `xml:"http://schemas.google.com/g/2005 email"`
	Properties []struct {
		Name  string `xml:"name,attr"`
		Value string `xml:"value,attr"`
	} `xml:"http://schemas.google.com/g/2005 extendedProperty"`
	BatchID string `xml:"http://schemas.google.com/gdata/batch id"`
	Status  struct {
		Code int `xml:"code,attr"`
	} `xml:"http://schemas.google.com/gdata/batch status"`
}

func (e entryIn) entry() Entry {
	entry := Entry{ID: e.ID, ETag: e.ETag, Name: cmp.Or(e.FullName, e.Title)}

	if entry.Name == "" && len(e.Emails) > 0 {
		entry.Name = e.Emails[0].Address
	}

	for _, property := range e.Properties {
		switch property.Name {
		case propertyPartnerID:
			// An unreadable ID becomes 0, which matches no person.
			entry.PartnerID, _ = strconv.ParseInt(property.Value, 10, 64)
		case propertyHash:
			entry.Hash = property.Value
		}
	}

	return entry
}

func contactCategory() categoryOut {
	return categoryOut{Scheme: nsData + "#kind", Term: nsContact + "#contact"}
}

// operationType is the name that Google uses for a type of change.
func operationType(kind Kind) string {
	if kind == Create {
		return "insert"
	}

	return string(kind)
}

func batchFeed(operations []Operation) feedOut {
	feed := feedOut{
		Xmlns:        nsAtom,
		XmlnsBatch:   nsBatch,
		XmlnsContact: nsContact,
		XmlnsData:    nsData,
		Category:     contactCategory(),
	}

	for i, operation := range operations {
		entry := entryOut{}

		if operation.Kind != Delete {
			entry = contactEntry(operation.Contact)
		}

		entry.BatchID = strconv.Itoa(i)
		entry.Operation = operationOut{Type: operationType(operation.Kind)}
		entry.Category = contactCategory()
		entry.ID = operation.Entry.ID
		entry.ETag = operation.Entry.ETag

		feed.Entries = append(feed.Entries, entry)
	}

	return feed
}

// relations leaves out the relations without a label. They are in the notes.
func relations(c contact.Contact) []relationOut {
	out := []relationOut{}

	for _, relation := range c.Relations {
		if relation.Label != "" {
			out = append(out, relationOut{Label: relation.Label, Name: relation.Name})
		}
	}

	return out
}

func contactEntry(c contact.Contact) entryOut {
	entry := entryOut{
		Name:      &nameOut{GivenName: c.GivenName, FamilyName: c.FamilyName, FullName: c.FullName()},
		Nickname:  c.ScoutName,
		Relations: relations(c),
		Properties: []propertyOut{
			{Name: propertyPartnerID, Value: strconv.FormatInt(c.PartnerID, 10)},
			{Name: propertyHash, Value: c.Hash()},
		},
	}

	if c.Birthday != "" {
		entry.Birthday = &birthdayOut{When: c.Birthday}
	}

	if c.MemberNumber != "" {
		entry.UserDefined = []userDefinedOut{{Key: contact.MemberNumberLabel, Value: c.MemberNumber}}
	}

	for _, function := range c.Functions {
		entry.UserDefined = append(entry.UserDefined, userDefinedOut{Key: function.Name, Value: function.Unit})
	}

	if notes := c.Notes(); notes != "" {
		entry.Content = &contentOut{Type: "text", Text: notes}
	}

	if c.Email != "" {
		entry.Emails = []emailOut{{Rel: relHome, Primary: true, Address: c.Email, DisplayName: c.FullName()}}
	}

	if c.Mobile != "" {
		entry.Phones = append(entry.Phones, phoneOut{Rel: relMobile, Primary: true, Number: c.Mobile})
	}

	if c.Phone != "" {
		entry.Phones = append(entry.Phones, phoneOut{Rel: relHome, Primary: c.Mobile == "", Number: c.Phone})
	}

	if formatted := c.FormattedAddress(); formatted != "" {
		entry.Address = &addressOut{
			Rel:       relHome,
			Primary:   true,
			Street:    c.Street,
			PostCode:  c.PostalCode,
			City:      c.City,
			Formatted: formatted,
		}
	}

	for i, organization := range c.Organizations {
		entry.Organization = append(entry.Organization, organizationOut{
			Rel:     relWork,
			Primary: i == 0,
			Name:    organization,
		})
	}

	return entry
}
