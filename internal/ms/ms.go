// Package ms reads contacts from Medlemsservice. It never writes.
package ms

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/rpc"
	"regexp"
	"slices"
	"strings"

	"arnested.dk/go/dockersecrets"
	"bitbucket.org/long174/go-odoo"
	"github.com/spejder/ms-google-contacts/internal/contact"
)

const (
	memberFunctionModel  = "member.function"
	memberProfileModel   = "member.profile"
	partnerRelationModel = "res.partner.relation.all"
)

var (
	// ErrLogin is returned when Medlemsservice refuses the login.
	ErrLogin = errors.New("the login to Medlemsservice failed, make sure that the username and the password are correct")

	errUnexpected = errors.New("unexpected answer from Medlemsservice")
	errNoAccess   = errors.New("no access to any of the relations, use --exclude-fields relations to sync without them")
	errNoFunction = errors.New("got no functions from Medlemsservice, use --exclude-fields functions to sync without them")
)

// Config is the login to Medlemsservice.
type Config struct {
	URL      string
	Database string
	Username string
	Password dockersecrets.Secret
}

// Options tells what to read in addition to the profiles.
type Options struct {
	Relations bool
	// Functions has the names of the functions to read. Upper and lower case
	// are the same, and a * matches any text.
	Functions []string
}

// memberFunction holds the fields that we read from a member.function.
type memberFunction struct {
	FunctionTypeID *odoo.Many2One `xmlrpc:"function_type_id"`
	OrganizationID *odoo.Many2One `xmlrpc:"organization_id"`
	ProfileID      *odoo.Many2One `xmlrpc:"profile_id"`
}

// memberProfile holds the fields that we read from a member.profile. The
// model has many more, and some of them hold sensitive data.
type memberProfile struct {
	Birthdate      *odoo.Time     `xmlrpc:"birthdate"`
	City           *odoo.String   `xmlrpc:"city"`
	DisplayName    *odoo.String   `xmlrpc:"display_name"`
	Email          *odoo.String   `xmlrpc:"email"`
	Firstname      *odoo.String   `xmlrpc:"firstname"`
	ID             *odoo.Int      `xmlrpc:"id"`
	Lastname       *odoo.String   `xmlrpc:"lastname"`
	MemberNumber   *odoo.String   `xmlrpc:"member_number"`
	MobileClean    *odoo.String   `xmlrpc:"mobile_clean"`
	OrganizationID *odoo.Many2One `xmlrpc:"organization_id"`
	PartnerID      *odoo.Many2One `xmlrpc:"partner_id"`
	Phone          *odoo.String   `xmlrpc:"phone"`
	RelationAllIDs *odoo.Relation `xmlrpc:"relation_all_ids"`
	ScoutName      *odoo.String   `xmlrpc:"scout_name"`
	Street         *odoo.String   `xmlrpc:"street"`
	Zip            *odoo.String   `xmlrpc:"zip"`
}

// partnerRelation holds the fields that we read from a
// res.partner.relation.all.
type partnerRelation struct {
	DisplayName     *odoo.String   `xmlrpc:"display_name"`
	ID              *odoo.Int      `xmlrpc:"id"`
	TypeSelectionID *odoo.Many2One `xmlrpc:"type_selection_id"`
}

// Contacts returns one contact per active profile with contact
// information that the user can access.
//
// The Odoo library has no timeout, so we do not wait for it after the
// context is done.
func Contacts(ctx context.Context, config Config, options Options, logger *slog.Logger) ([]contact.Contact, error) {
	type result struct {
		contacts []contact.Contact
		err      error
	}

	done := make(chan result, 1)

	go func() {
		contacts, err := read(config, options, logger)
		done <- result{contacts: contacts, err: err}
	}()

	select {
	case <-ctx.Done():
		return nil, fmt.Errorf("reading from Medlemsservice: %w", ctx.Err())
	case r := <-done:
		return r.contacts, r.err
	}
}

// read reads the profiles. The Odoo library panics if the type of a value
// is not what it expects, so we convert that to an error.
//
//nolint:nonamedreturns // The deferred function sets them.
func read(config Config, options Options, logger *slog.Logger) (contacts []contact.Contact, err error) {
	defer func() {
		if r := recover(); r != nil {
			contacts, err = nil, fmt.Errorf("%w: %v", errUnexpected, r)
		}
	}()

	client, err := login(config)
	if err != nil {
		return nil, err
	}

	defer client.Close()

	profiles, err := readProfiles(client, options.Relations)
	if err != nil {
		return nil, err
	}

	relations := map[int64]partnerRelation{}
	if options.Relations {
		relations, err = readAllRelations(client, profiles, logger)
		if err != nil {
			return nil, err
		}
	}

	functions, err := readFunctions(client, profiles, options.Functions, logger)
	if err != nil {
		return nil, err
	}

	for _, profile := range profiles {
		if profile.PartnerID == nil {
			logger.Warn("Skipping a profile without a partner", "profile_id", profile.ID.Get())

			continue
		}

		c := toContact(profile, relations)
		c.Functions = functions[profile.ID.Get()]

		contacts = append(contacts, c)
	}

	return contacts, nil
}

// login creates a client. Odoo answers false, and not an ID, if the login
// is wrong. That makes the library panic.
//
//nolint:nonamedreturns // The deferred function sets them.
func login(config Config) (client *odoo.Client, err error) {
	defer func() {
		if r := recover(); r != nil {
			client, err = nil, ErrLogin
		}
	}()

	client, err = odoo.NewClient(&odoo.ClientConfig{
		Admin:    config.Username,
		Password: config.Password.Reveal(),
		Database: config.Database,
		URL:      strings.TrimSuffix(config.URL, "/"),
	})
	if err != nil {
		return nil, fmt.Errorf("connecting to Medlemsservice: %w", err)
	}

	return client, nil
}

func readProfiles(client *odoo.Client, withRelations bool) ([]memberProfile, error) {
	criteria := odoo.NewCriteria().
		Add("can_access_contact_info", "=", true).
		Add("state", "!=", "inactive").
		Add("state", "!=", "cancelled").
		Add("state", "!=", "draft")

	fields := []string{
		"birthdate",
		"city",
		"email",
		"firstname",
		"id",
		"lastname",
		"member_number",
		"mobile_clean",
		"organization_id",
		"partner_id",
		"phone",
		"scout_name",
		"street",
		"zip",
	}

	// Relations are expensive for Medlemsservice to compute, so only
	// fetch them when we need them.
	if withRelations {
		fields = append(fields, "display_name", "relation_all_ids")
	}

	profiles := []memberProfile{}

	err := client.SearchRead(memberProfileModel, criteria, odoo.NewOptions().FetchFields(fields...), &profiles)
	if err != nil {
		return nil, fmt.Errorf("reading member profiles: %w", err)
	}

	return profiles, nil
}

// readFunctions returns the functions with one of the names, by profile ID.
//
// All errors stop the run. Without the functions, the sync would remove them
// from the contacts in Google. No functions at all is also an error, because a
// search leaves out what the user cannot access.
func readFunctions(
	client *odoo.Client, profiles []memberProfile, names []string, logger *slog.Logger,
) (map[int64][]contact.Function, error) {
	byProfile := map[int64][]contact.Function{}

	if len(profiles) == 0 || len(names) == 0 {
		return byProfile, nil
	}

	ids := make([]int64, 0, len(profiles))
	for _, profile := range profiles {
		ids = append(ids, profile.ID.Get())
	}

	functions := []memberFunction{}
	criteria := odoo.NewCriteria().Add("profile_id", "in", ids)
	options := odoo.NewOptions().FetchFields("function_type_id", "organization_id", "profile_id")

	err := client.SearchRead(memberFunctionModel, criteria, options, &functions)
	if err != nil {
		return nil, fmt.Errorf("reading functions, use --exclude-fields functions to sync without them: %w", err)
	}

	if len(functions) == 0 {
		return nil, errNoFunction
	}

	for _, function := range functions {
		if function.FunctionTypeID == nil || function.OrganizationID == nil || function.ProfileID == nil {
			continue
		}

		id := function.ProfileID.ID
		byProfile[id] = append(byProfile[id], contact.Function{
			Name: strings.TrimSpace(function.FunctionTypeID.Name),
			Unit: strings.TrimSpace(function.OrganizationID.Name),
		})
	}

	selectFunctions(byProfile, names, logger)

	return byProfile, nil
}

// namePattern matches a whole name. Upper and lower case are the same, and a
// * in the name matches any text.
func namePattern(name string) *regexp.Regexp {
	return regexp.MustCompile("(?is)^" + strings.ReplaceAll(regexp.QuoteMeta(name), `\*`, ".*") + "$")
}

// selectFunctions keeps the functions with one of the names, and sorts them.
// The order must be stable, or the contact looks changed.
func selectFunctions(byProfile map[int64][]contact.Function, names []string, logger *slog.Logger) {
	found := make([]bool, len(names))
	patterns := make([]*regexp.Regexp, 0, len(names))

	for _, name := range names {
		patterns = append(patterns, namePattern(name))
	}

	for id, functions := range byProfile {
		functions = slices.DeleteFunc(functions, func(function contact.Function) bool {
			unwanted := true

			// Look at all the patterns, because several can match.
			for i, pattern := range patterns {
				if pattern.MatchString(function.Name) {
					found[i] = true
					unwanted = false
				}
			}

			return unwanted
		})

		slices.SortFunc(functions, func(a, b contact.Function) int {
			return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.Unit, b.Unit))
		})

		byProfile[id] = slices.Compact(functions)
	}

	for i, name := range names {
		if !found[i] {
			logger.Info("No contact has this function, make sure that the name is as in Medlemsservice", "function", name)
		}
	}
}

// readAllRelations returns the relations of all profiles by relation ID.
//
// It leaves out the relations that the user cannot access. All other errors
// stop the run. Without the relations, the sync would remove them from the
// contacts in Google.
func readAllRelations(
	client *odoo.Client, profiles []memberProfile, logger *slog.Logger,
) (map[int64]partnerRelation, error) {
	ids := []int64{}
	for _, profile := range profiles {
		ids = append(ids, profile.RelationAllIDs.Get()...)
	}

	slices.Sort(ids)
	ids = slices.Compact(ids)

	byID := make(map[int64]partnerRelation, len(ids))

	if len(ids) == 0 {
		return byID, nil
	}

	refused, err := readRelations(client, ids, byID)
	if err != nil {
		return nil, err
	}

	if len(byID) == 0 {
		return nil, errNoAccess
	}

	if len(refused) > 0 {
		logger.Warn("No access to some of the relations, so they are left out", "relation_ids", refused)
	}

	return byID, nil
}

// accessFault reports if Medlemsservice answered that the user cannot see
// some of the records. Odoo uses the codes 2 (for example a missing record),
// 3 (access denied) and 4 (access error). The library only gives us a text.
func accessFault(err error) bool {
	fault, ok := errors.AsType[rpc.ServerError](err)

	return ok && slices.ContainsFunc([]string{"Fault(2):", "Fault(3):", "Fault(4):"}, func(prefix string) bool {
		return strings.HasPrefix(fault.Error(), prefix)
	})
}

// readRelations adds the relations to byID, and returns the IDs of those
// that the user cannot access.
//
// Medlemsservice refuses the whole call if the user cannot access one of the
// relations. We then try each half of the list, until we know which ones.
func readRelations(client *odoo.Client, ids []int64, byID map[int64]partnerRelation) ([]int64, error) {
	relations := []partnerRelation{}

	options := odoo.NewOptions().FetchFields("display_name", "type_selection_id")

	err := client.Read(partnerRelationModel, ids, options, &relations)

	switch {
	case err == nil:
		for _, relation := range relations {
			byID[relation.ID.Get()] = relation
		}

		return nil, nil
	case len(ids) > 1:
		half := len(ids) / 2 //nolint:mnd // Two halves.

		first, err := readRelations(client, ids[:half], byID)
		if err != nil {
			return nil, err
		}

		second, err := readRelations(client, ids[half:], byID)
		if err != nil {
			return nil, err
		}

		return slices.Concat(first, second), nil
	case accessFault(err):
		return ids, nil
	default:
		return nil, fmt.Errorf("reading partner relations: %w", err)
	}
}

// toRelation splits the display name of a relation, which is the name of
// the person, the label and the name of the other person. If we cannot find
// the label, the relation gets the text without a label.
func toRelation(relation partnerRelation, person string) contact.Relation {
	text := strings.TrimSpace(strings.Replace(relation.DisplayName.Get(), person, "", 1))

	if relation.TypeSelectionID == nil {
		return contact.Relation{Name: text}
	}

	label := strings.TrimSpace(relation.TypeSelectionID.Name)

	name, found := strings.CutPrefix(text, label+" ")
	if !found {
		return contact.Relation{Name: text}
	}

	return contact.Relation{Label: label, Name: strings.TrimSpace(name)}
}

func toContact(profile memberProfile, relations map[int64]partnerRelation) contact.Contact {
	c := contact.Contact{
		PartnerID:    profile.PartnerID.ID,
		ProfileID:    profile.ID.Get(),
		GivenName:    strings.TrimSpace(profile.Firstname.Get()),
		FamilyName:   strings.TrimSpace(profile.Lastname.Get()),
		ScoutName:    strings.TrimSpace(profile.ScoutName.Get()),
		MemberNumber: profile.MemberNumber.Get(),
		Email:        strings.TrimSpace(profile.Email.Get()),
		Mobile:       strings.TrimSpace(profile.MobileClean.Get()),
		Phone:        strings.TrimSpace(profile.Phone.Get()),
		Street:       strings.TrimSpace(profile.Street.Get()),
		PostalCode:   strings.TrimSpace(profile.Zip.Get()),
		City:         strings.TrimSpace(profile.City.Get()),
	}

	if birthday := profile.Birthdate.Get(); !birthday.IsZero() {
		c.Birthday = birthday.Format("2006-01-02")
	}

	if profile.OrganizationID != nil {
		c.Organizations = []string{profile.OrganizationID.Name}
	}

	for _, id := range profile.RelationAllIDs.Get() {
		relation := toRelation(relations[id], profile.DisplayName.Get())
		if relation.Name != "" {
			c.Relations = append(c.Relations, relation)
		}
	}

	// The order must be stable, or the contact looks changed.
	slices.SortFunc(c.Relations, func(a, b contact.Relation) int {
		return cmp.Or(cmp.Compare(a.Label, b.Label), cmp.Compare(a.Name, b.Name))
	})

	return c
}
