package contact

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Field is a part of a contact that can be excluded.
type Field string

// The fields that can be excluded. The name is always included.
const (
	FieldAddress      Field = "address"
	FieldBirthday     Field = "birthday"
	FieldEmail        Field = "email"
	FieldFunctions    Field = "functions"
	FieldMemberNumber Field = "member-number"
	FieldOrganization Field = "organization"
	FieldPhone        Field = "phone"
	FieldRelations    Field = "relations"
	FieldScoutName    Field = "scout-name"
)

// ErrUnknownField is returned for a field name that does not exist.
var ErrUnknownField = errors.New("unknown field")

// Fields returns all the fields that can be excluded.
func Fields() []Field {
	return []Field{
		FieldAddress, FieldBirthday, FieldEmail, FieldFunctions,
		FieldMemberNumber, FieldOrganization, FieldPhone, FieldRelations, FieldScoutName,
	}
}

// ParseFields converts names to fields. It ignores empty names.
func ParseFields(names []string) ([]Field, error) {
	fields := []Field{}

	for _, name := range names {
		field := Field(strings.TrimSpace(name))

		if field == "" {
			continue
		}

		if !slices.Contains(Fields(), field) {
			return nil, fmt.Errorf("%w: %q", ErrUnknownField, field)
		}

		fields = append(fields, field)
	}

	return fields, nil
}

// Without returns the contact without the given fields.
//
//nolint:cyclop // One simple case per field.
func (c Contact) Without(fields []Field) Contact {
	for _, field := range fields {
		switch field {
		case FieldAddress:
			c.Street, c.PostalCode, c.City = "", "", ""
		case FieldBirthday:
			c.Birthday = ""
		case FieldEmail:
			c.Email = ""
		case FieldFunctions:
			c.Functions = nil
		case FieldMemberNumber:
			c.MemberNumber = ""
		case FieldOrganization:
			c.Organizations = nil
		case FieldPhone:
			c.Mobile, c.Phone = "", ""
		case FieldRelations:
			c.Relations = nil
		case FieldScoutName:
			c.ScoutName = ""
		}
	}

	return c
}
