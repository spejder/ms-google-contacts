package main

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"encoding/xml"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

// fakeOdoo answers like Medlemsservice. The profiles are XML-RPC structs.
type fakeOdoo struct {
	profiles    []string
	refuseLogin bool
	// relationFaults has the fault code for each relation that fails.
	relationFaults map[string]int
	noRelationType bool
	relationsAsked int
	functions      []string
	functionFault  bool
	functionsAsked int
}

func member(name, value string) string {
	return "<member><name>" + name + "</name><value>" + value + "</value></member>"
}

func many2one(id int, name string) string {
	return fmt.Sprintf("<array><data><value><int>%d</int></value>"+
		"<value><string>%s</string></value></data></array>", id, name)
}

func profile(id, partner int, name, organization string, relations ...int) string {
	ids := &strings.Builder{}
	for _, relation := range relations {
		_, _ = fmt.Fprintf(ids, "<value><int>%d</int></value>", relation)
	}

	return "<value><struct>" +
		member("id", fmt.Sprintf("<int>%d</int>", id)) +
		member("partner_id", many2one(partner, name)) +
		member("organization_id", many2one(1, organization)) +
		member("firstname", "<string>"+name+"</string>") +
		member("lastname", "<string>Klump</string>") +
		member("display_name", "<string>"+name+" Klump</string>") +
		member("email", "<string>"+name+"@example.com</string>") +
		member("birthdate", "<string>2010-02-03</string>") +
		member("phone", "<boolean>0</boolean>") +
		member("relation_all_ids", "<array><data>"+ids.String()+"</data></array>") +
		"</struct></value>"
}

func function(profile int, name, unit string) string {
	return "<value><struct>" +
		member("function_type_id", many2one(1, name)) +
		member("organization_id", many2one(2, unit)) +
		member("profile_id", many2one(profile, "Name")) +
		"</struct></value>"
}

func fault(w io.Writer, code int) {
	_, _ = io.WriteString(w, "<?xml version='1.0'?><methodResponse><fault><value><struct>"+
		member("faultCode", fmt.Sprintf("<int>%d</int>", code))+
		member("faultString", "<string>Fault</string>")+
		"</struct></value></fault></methodResponse>")
}

func (f *fakeOdoo) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	request := string(body)

	answer := func(value string) {
		_, _ = io.WriteString(w, "<?xml version='1.0'?><methodResponse><params><param><value>"+
			value+"</value></param></params></methodResponse>")
	}

	switch {
	case strings.Contains(request, "authenticate"):
		if f.refuseLogin || !strings.Contains(request, ">correcthorse<") {
			answer("<boolean>0</boolean>")
		} else {
			answer("<int>5</int>")
		}
	case strings.Contains(request, "member.function"):
		f.functionsAsked++

		if f.functionFault {
			fault(w, 1)
		} else {
			answer("<array><data>" + strings.Join(f.functions, "") + "</data></array>")
		}
	case strings.Contains(request, "search_read"):
		answer("<array><data>" + strings.Join(f.profiles, "") + "</data></array>")
	default:
		f.relationsAsked++

		relations := &strings.Builder{}

		for _, id := range askedRelations(request) {
			if code := f.relationFaults[id]; code != 0 {
				fault(w, code)

				return
			}

			relations.WriteString(f.relation(id))
		}

		answer("<array><data>" + relations.String() + "</data></array>")
	}
}

// askedRelations returns the relation IDs in a request. The first number in
// the request is the ID of the user.
func askedRelations(request string) []string {
	matches := regexp.MustCompile(`<int>(\d+)</int>`).FindAllStringSubmatch(request, -1)[1:]
	ids := make([]string, 0, len(matches))

	for _, match := range matches {
		ids = append(ids, match[1])
	}

	return ids
}

func (f *fakeOdoo) relation(id string) string {
	relationType := many2one(4, "Barn af")
	if f.noRelationType {
		relationType = "<boolean>0</boolean>"
	}

	parent := map[string]string{"9": "Mor", "10": "Far", "11": "Bonusfar"}[id]

	return "<value><struct>" + member("id", "<int>"+id+"</int>") +
		member("type_selection_id", relationType) +
		member("display_name", "<string>Rasmus Klump Barn af "+parent+" Klump</string>") +
		"</struct></value>"
}

// fakeGoogle keeps the contacts that it gets.
type fakeGoogle struct {
	entries map[string]string
	nextID  int
	batches int
}

const googleFeed = `<feed xmlns='http://www.w3.org/2005/Atom' xmlns:gd='http://schemas.google.com/g/2005'
 xmlns:gContact='http://schemas.google.com/contact/2008' xmlns:batch='http://schemas.google.com/gdata/batch'>`

func (f *fakeGoogle) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/token" {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"access_token":"secret","token_type":"Bearer","expires_in":3600}`)

		return
	}

	if r.Header.Get("Authorization") != "Bearer secret" {
		w.WriteHeader(http.StatusUnauthorized)

		return
	}

	_, _ = io.WriteString(w, googleFeed)

	if r.Method == http.MethodPost {
		f.batch(w, r)
	} else {
		for id, content := range f.entries {
			_, _ = fmt.Fprintf(w, "<entry gd:etag='e'><id>%s</id>%s</entry>", id, content)
		}
	}

	_, _ = io.WriteString(w, "</feed>")
}

func (f *fakeGoogle) batch(w io.Writer, r *http.Request) {
	f.batches++

	request := struct {
		Entries []struct {
			BatchID   string `xml:"http://schemas.google.com/gdata/batch id"`
			ID        string `xml:"http://www.w3.org/2005/Atom id"`
			Operation struct {
				Type string `xml:"type,attr"`
			} `xml:"http://schemas.google.com/gdata/batch operation"`
			Content string `xml:",innerxml"`
		} `xml:"entry"`
	}{}

	_ = xml.NewDecoder(r.Body).Decode(&request)

	drop := regexp.MustCompile(`<batch:[^>]*>[^<]*</batch:[^>]*>|<id>[^<]*</id>`)

	for _, entry := range request.Entries {
		content := drop.ReplaceAllString(entry.Content, "")

		switch entry.Operation.Type {
		case "insert":
			f.nextID++
			f.entries[fmt.Sprintf("http://google/%d", f.nextID)] = content
		case "update":
			f.entries[entry.ID] = content
		case "delete":
			delete(f.entries, entry.ID)
		}

		_, _ = fmt.Fprintf(w, "<entry><batch:id>%s</batch:id><batch:status code='200'/></entry>", entry.BatchID)
	}
}

func (f *fakeGoogle) all() string {
	return strings.Join(slices.Collect(maps.Values(f.entries)), "")
}

type environment struct {
	odoo   *fakeOdoo
	google *fakeGoogle
	// secrets has the Docker secrets.
	secrets fstest.MapFS
	args    []string
}

func setup(t *testing.T) *environment {
	t.Helper()

	env := &environment{
		odoo: &fakeOdoo{profiles: []string{
			profile(1, 101, "Rasmus", "Test Gruppe", 9),
			profile(2, 102, "Pingo", "Test Gruppe"),
			profile(3, 101, "Rasmus", "Test Korps", 9),
		}, functions: []string{function(1, "Webansvarlig", "Test Gruppe")}},
		google:  &fakeGoogle{entries: map[string]string{}},
		secrets: fstest.MapFS{},
	}

	odooServer := httptest.NewTestServer(t, env.odoo)
	odooServer.Start()

	googleServer := httptest.NewTestServer(t, env.google)
	googleServer.Start()

	directory := t.TempDir()
	passwordFile := filepath.Join(directory, "password")
	keyFile := filepath.Join(directory, "account.json")

	writeFile(t, passwordFile, []byte("correcthorse\n"))
	writeFile(t, keyFile, serviceAccount(t, googleServer.URL+"/token"))

	t.Setenv("MS_PASSWORD", "")
	t.Setenv("MS_PASSWORD_FILE", passwordFile)
	t.Setenv("MS_USERNAME", "123")
	t.Setenv("MS_URL", odooServer.URL)
	t.Setenv("GOOGLE_DOMAIN", "example.com")
	t.Setenv("GOOGLE_SUBJECT", "admin@example.com")
	t.Setenv("GOOGLE_SERVICE_ACCOUNT_FILE", keyFile)

	env.args = []string{"--google-url", googleServer.URL}

	return env
}

func writeFile(t *testing.T, path string, content []byte) {
	t.Helper()

	err := os.WriteFile(path, content, 0o600)
	if err != nil {
		t.Fatal(err)
	}
}

func serviceAccount(t *testing.T, tokenURL string) []byte {
	t.Helper()

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}

	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}

	account, err := json.Marshal(map[string]string{
		"type":         "service_account",
		"client_email": "test@example.iam.gserviceaccount.com",
		"private_key":  string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})),
		"token_uri":    tokenURL,
	})
	if err != nil {
		t.Fatal(err)
	}

	return account
}

// run runs a command, makes sure that the exit code is right, and
// returns the output and the log.
func (e *environment) run(t *testing.T, want int, command string, args ...string) (string, string) {
	t.Helper()

	stdout, stderr := &bytes.Buffer{}, &bytes.Buffer{}

	all := append([]string{"ms-google-contacts", command}, append(e.args, args...)...)

	if code := run(t.Context(), all, e.secrets, stdout, stderr); code != want {
		t.Fatalf("got exit code %d, want %d\n%s", code, want, stderr)
	}

	return stdout.String(), stderr.String()
}

//nolint:cyclop,paralleltest // The setup sets environment variables.
func TestSync(t *testing.T) {
	env := setup(t)

	output, _ := env.run(t, exitOK, "sync", "--dry-run")
	if output != "create\t101\tRasmus Klump\ncreate\t102\tPingo Klump\n" || env.google.batches != 0 {
		t.Errorf("unexpected dry run after %d batches:\n%s", env.google.batches, output)
	}

	_, log := env.run(t, exitOK, "sync")
	if !strings.Contains(log, "msg=Starting version=dev sha=") {
		t.Errorf("the version is not in the log:\n%s", log)
	}

	if len(env.google.entries) != 2 {
		t.Fatalf("got %d contacts, want 2", len(env.google.entries))
	}

	for _, want := range []string{
		`<gContact:relation label="Barn af">Mor Klump</gContact:relation>`,
		"Test Korps", `when="2010-02-03"`, "Rasmus@example.com",
	} {
		if !strings.Contains(env.google.all(), want) {
			t.Errorf("%q is missing in Google:\n%s", want, env.google.all())
		}
	}

	if strings.Contains(log, "Rasmus") || strings.Contains(log, "correcthorse") {
		t.Errorf("the log has personal data:\n%s", log)
	}

	_, log = env.run(t, exitOK, "sync")
	if env.google.batches != 1 || !strings.Contains(log, "unchanged=2") {
		t.Errorf("the second run must not change anything:\n%s", log)
	}

	env.odoo.profiles[1] = profile(2, 102, "Pingo", "Ny Gruppe")

	_, log = env.run(t, exitOK, "sync")
	if !strings.Contains(log, "update=1") || !strings.Contains(env.google.all(), "Ny Gruppe") {
		t.Errorf("the change is not in Google:\n%s", log)
	}
}

//nolint:paralleltest // The setup sets environment variables.
func TestSafetyStop(t *testing.T) {
	env := setup(t)
	env.google.entries["http://google/foreign"] = "<title>Foreign</title>"

	env.run(t, exitSafetyStop, "sync")

	output, _ := env.run(t, exitSafetyStop, "sync", "--dry-run")
	if !strings.Contains(output, "delete\t0\tForeign") {
		t.Errorf("the dry run must show the delete:\n%s", output)
	}

	if env.google.batches != 0 {
		t.Fatal("a safety stop must not change anything")
	}

	env.run(t, exitOK, "sync", "--max-delete-percent", "100")

	if len(env.google.entries) != 2 || strings.Contains(env.google.all(), "Foreign") {
		t.Errorf("unexpected contacts:\n%s", env.google.all())
	}

	env.odoo.profiles = nil

	env.run(t, exitSafetyStop, "sync", "--max-delete-percent", "100")

	if len(env.google.entries) != 2 {
		t.Error("an empty answer from Medlemsservice must not delete anything")
	}
}

//nolint:paralleltest // The setup sets environment variables.
func TestExcludeFields(t *testing.T) {
	env := setup(t)

	env.run(t, exitOK, "sync", "--exclude-fields", "relations,birthday")

	if strings.Contains(env.google.all(), "Barn af") || strings.Contains(env.google.all(), "2010") {
		t.Errorf("excluded fields are in Google:\n%s", env.google.all())
	}

	if env.odoo.relationsAsked != 0 {
		t.Error("excluded relations must not be read")
	}

	env.run(t, exitError, "sync", "--exclude-fields", "shoe-size")
}

func functionField(name, unit string) string {
	return `<gContact:userDefinedField key="` + name + `" value="` + unit + `">`
}

//nolint:paralleltest // The setup sets environment variables.
func TestFunctions(t *testing.T) {
	env := setup(t)
	env.odoo.functions = []string{
		function(1, "Afdelingsleder", "Mini"),
		function(3, "Afdelingsleder", "Junior"),
		function(2, "Enhedsmedlemskab", "Mini"),
		function(2, "Udvalgsmedlem", "Test Udvalg"),
		function(2, "Bestyrelsesformand", "Test Gruppe"),
		function(2, "Medlem af gruppebestyrelsen", "Test Gruppe"),
		function(2, "Revisorsuppleant", "Test Korps"),
		function(2, "Webansvarlig", "Test Gruppe"),
	}

	_, log := env.run(t, exitOK, "sync")

	google := env.google.all()

	// Profile 1 and 3 are the same person.
	if !strings.Contains(google, functionField("Afdelingsleder", "Mini")+
		"</gContact:userDefinedField>"+functionField("Afdelingsleder", "Junior")) {
		t.Errorf("the two units are not in the same contact:\n%s", google)
	}

	for _, want := range []string{
		functionField("Enhedsmedlemskab", "Mini"),
		functionField("Udvalgsmedlem", "Test Udvalg"),
		functionField("Bestyrelsesformand, Medlem af gruppebestyrelsen", "Test Gruppe"),
		functionField("Revisorsuppleant", "Test Korps"),
	} {
		if !strings.Contains(google, want) {
			t.Errorf("%q is missing in Google:\n%s", want, google)
		}
	}

	if strings.Contains(google, "Webansvarlig") {
		t.Errorf("a function that is not in the list is in Google:\n%s", google)
	}

	if !strings.Contains(log, "function=Gruppekasserer") || strings.Contains(log, "function=Afdelingsleder") {
		t.Errorf("the log must have the functions that nobody has:\n%s", log)
	}

	slices.Reverse(env.odoo.functions)

	_, log = env.run(t, exitOK, "sync")
	if !strings.Contains(log, "unchanged=2") {
		t.Errorf("the order from Medlemsservice must not matter:\n%s", log)
	}

	env.run(t, exitOK, "sync", "--functions", "webansvarlig, Kok")

	google = env.google.all()
	if !strings.Contains(google, functionField("Webansvarlig", "Test Gruppe")) || strings.Contains(google, "Mini") {
		t.Errorf("the setting must replace the default list:\n%s", google)
	}
}

func TestFunctionsVariable(t *testing.T) {
	env := setup(t)
	env.odoo.functions = []string{function(1, "Gruppeleder", "Test Gruppe"), function(2, "Kok", "Mini")}

	t.Setenv("FUNCTIONS", "kok")
	env.run(t, exitOK, "sync")

	if google := env.google.all(); !strings.Contains(google, "Kok") || strings.Contains(google, "Gruppeleder") {
		t.Errorf("the variable must replace the default list:\n%s", google)
	}

	t.Setenv("FUNCTIONS", "")
	env.run(t, exitOK, "sync")

	if google := env.google.all(); strings.Contains(google, "Kok") || strings.Contains(google, "Gruppeleder") {
		t.Errorf("an empty variable must select no functions:\n%s", google)
	}

	env.run(t, exitOK, "sync", "--functions", "Gruppeleder")

	if !strings.Contains(env.google.all(), "Gruppeleder") {
		t.Error("the flag must win over an empty variable")
	}
}

//nolint:paralleltest // The setup sets environment variables.
func TestUnreadableFunctions(t *testing.T) {
	env := setup(t)
	env.odoo.functions = []string{function(1, "Gruppeleder", "Test Gruppe")}

	env.run(t, exitOK, "sync")

	env.odoo.functionFault = true

	env.run(t, exitError, "sync")

	if env.google.batches != 1 || !strings.Contains(env.google.all(), "Gruppeleder") {
		t.Error("an error must not change the contacts in Google")
	}

	// A search leaves out what the user cannot access.
	env.odoo.functionFault = false
	env.odoo.functions = nil

	_, log := env.run(t, exitError, "sync")

	if env.google.batches != 1 || !strings.Contains(log, "got no functions") {
		t.Errorf("no functions at all must stop the run:\n%s", log)
	}

	asked := env.odoo.functionsAsked

	env.run(t, exitOK, "sync", "--exclude-fields", "functions")

	if env.odoo.functionsAsked != asked || strings.Contains(env.google.all(), "Gruppeleder") {
		t.Error("excluded functions must not be read or stay in Google")
	}
}

//nolint:paralleltest // The setup sets environment variables.
func TestRefusedRelation(t *testing.T) {
	env := setup(t)
	env.odoo.profiles[0] = profile(1, 101, "Rasmus", "Test Gruppe", 9, 10, 11)
	env.odoo.relationFaults = map[string]int{"10": 4}

	_, log := env.run(t, exitOK, "sync")

	google := env.google.all()
	if !strings.Contains(google, "Mor Klump") || !strings.Contains(google, "Bonusfar Klump") {
		t.Errorf("the relations that the user can access must stay:\n%s", google)
	}

	if strings.Contains(google, "Far Klump") || !strings.Contains(log, "relation_ids=[10]") {
		t.Errorf("the log must have the refused relation:\n%s", log)
	}

	// 1 is an error in Medlemsservice, and not a refused relation.
	env.odoo.relationFaults["10"] = 1
	batches := env.google.batches

	env.run(t, exitError, "sync")

	if env.google.batches != batches {
		t.Error("an error in one relation must not change the contacts in Google")
	}
}

//nolint:paralleltest // The setup sets environment variables.
func TestUnreadableRelations(t *testing.T) {
	env := setup(t)

	env.run(t, exitOK, "sync")

	// 1 is an error in Medlemsservice, and 4 is no access.
	for _, code := range []int{1, 4} {
		env.odoo.relationFaults = map[string]int{"9": code}

		env.run(t, exitError, "sync")

		if env.google.batches != 1 || !strings.Contains(env.google.all(), "Barn af") {
			t.Errorf("fault %d changed the contacts in Google", code)
		}
	}

	env.run(t, exitOK, "sync", "--exclude-fields", "relations")
}

//nolint:paralleltest // The setup sets environment variables.
func TestUnexpectedArgument(t *testing.T) {
	env := setup(t)

	for _, command := range []string{"sync", "export"} {
		_, log := env.run(t, exitError, command, "dry-run")
		if !strings.Contains(log, "unexpected argument") {
			t.Errorf("unexpected log:\n%s", log)
		}
	}

	if env.google.batches != 0 {
		t.Error("a wrong command must not change anything")
	}
}

//nolint:paralleltest // The setup sets environment variables.
func TestRelationWithoutType(t *testing.T) {
	env := setup(t)
	env.odoo.noRelationType = true

	_, log := env.run(t, exitOK, "sync")

	if !strings.Contains(env.google.all(), `<content type="text">Barn af Mor Klump</content>`) {
		t.Errorf("the relation is not in the notes:\n%s", env.google.all())
	}

	if !strings.Contains(log, "level=WARN") || strings.Contains(log, "Klump") {
		t.Errorf("unexpected log:\n%s", log)
	}
}

func TestRevision(t *testing.T) {
	t.Parallel()

	sha := debug.BuildSetting{Key: "vcs.revision", Value: "abc123"}

	for want, info := range map[string]*debug.BuildInfo{
		"unknown": nil,
		"abc123": {Settings: []debug.BuildSetting{
			sha, {Key: "vcs.modified", Value: "false"},
		}},
		"abc123-dirty": {Settings: []debug.BuildSetting{
			sha, {Key: "vcs.modified", Value: "true"},
		}},
	} {
		if got := revision(info); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

func TestLicense(t *testing.T) {
	t.Parallel()

	for argument, want := range map[string]string{
		"license": "Permission is hereby granted, free of charge",
		"help":    "COPYRIGHT:\n   MIT License, run `ms-google-contacts license` to view",
	} {
		stdout, stderr := &bytes.Buffer{}, &bytes.Buffer{}

		code := run(t.Context(), []string{"ms-google-contacts", argument}, fstest.MapFS{}, stdout, stderr)
		if code != exitOK || !strings.Contains(stdout.String(), want) {
			t.Errorf("%s: got exit code %d and\n%s%s", argument, code, stdout, stderr)
		}
	}
}

// The timeout leaves a request to Medlemsservice that can still run, so
// this test must not change the fake server afterwards.
//
//nolint:paralleltest // The setup sets environment variables.
func TestTimeout(t *testing.T) {
	env := setup(t)

	env.run(t, exitError, "sync", "--timeout", "1ns")
}

func TestErrors(t *testing.T) {
	env := setup(t)

	env.run(t, exitError, "sync", "--max-delete-percent", "101")

	env.odoo.refuseLogin = true

	_, log := env.run(t, exitError, "sync")
	if !strings.Contains(log, "the login to Medlemsservice failed") {
		t.Errorf("unexpected log:\n%s", log)
	}

	t.Setenv("MS_PASSWORD_FILE", "")

	_, log = env.run(t, exitError, "sync")
	if !strings.Contains(log, "set MS_PASSWORD_FILE or add the Docker secret") {
		t.Errorf("unexpected log:\n%s", log)
	}
}

func TestDockerSecrets(t *testing.T) {
	env := setup(t)

	key, err := os.ReadFile(os.Getenv("GOOGLE_SERVICE_ACCOUNT_FILE")) //nolint:gosec // The test chooses the file.
	if err != nil {
		t.Fatal(err)
	}

	env.secrets["ms_password"] = &fstest.MapFile{Data: []byte("wrong")}
	env.secrets["google_service_account"] = &fstest.MapFile{Data: []byte("wrong")}

	// The settings win over the Docker secrets.
	env.run(t, exitOK, "sync")

	t.Setenv("MS_PASSWORD_FILE", "")
	t.Setenv("GOOGLE_SERVICE_ACCOUNT_FILE", "")

	env.secrets["ms_password"] = &fstest.MapFile{Data: []byte("correcthorse\n")}
	env.secrets["google_service_account"] = &fstest.MapFile{Data: key}

	env.run(t, exitOK, "sync")

	env.secrets["ms_password"] = &fstest.MapFile{Data: []byte("\n")}

	_, log := env.run(t, exitError, "sync")
	if !strings.Contains(log, "the secret is empty") {
		t.Errorf("unexpected log:\n%s", log)
	}

	delete(env.secrets, "google_service_account")

	_, log = env.run(t, exitError, "export")
	if !strings.Contains(log, "set --google-service-account-file or add the Docker secret") {
		t.Errorf("unexpected log:\n%s", log)
	}
}

//nolint:paralleltest // The setup sets environment variables.
func TestExport(t *testing.T) {
	env := setup(t)
	env.google.entries["http://google/foreign"] = "<title>Foreign</title>"

	output, _ := env.run(t, exitOK, "export")
	if !strings.Contains(output, "<title>Foreign</title>") {
		t.Errorf("unexpected export:\n%s", output)
	}
}
