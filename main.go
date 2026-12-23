// The ms-google-contacts command syncs contacts from Medlemsservice to
// the shared external contacts of a Google Workspace domain.
package main

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/signal"
	"runtime/debug"
	"slices"
	"strings"
	"syscall"
	"time"

	"arnested.dk/go/dockersecrets"
	"github.com/spejder/ms-google-contacts/internal/contact"
	"github.com/spejder/ms-google-contacts/internal/ms"
	"github.com/spejder/ms-google-contacts/internal/sharedcontacts"
	"github.com/spejder/ms-google-contacts/internal/syncer"
	"github.com/urfave/cli/v3"
)

const (
	exitOK = iota
	exitError
	exitSafetyStop
	exitIncomplete
)

const (
	defaultMaxDeletePercent = 20
	defaultTimeout          = 15 * time.Minute
	maxPercent              = 100
	functionsVariable       = "FUNCTIONS"
)

// The names of the Docker secrets.
const (
	passwordSecret       = "ms_password"
	serviceAccountSecret = "google_service_account"
)

var (
	errPercent  = errors.New("the value must be from 0 to 100")
	errArgument = errors.New("unexpected argument")
)

var (
	// version is set at compile time.
	version = "dev"

	//go:embed LICENSE.md
	license string
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args, os.DirFS(dockersecrets.Dir), os.Stdout, os.Stderr)

	stop()
	os.Exit(code)
}

// run runs the command and returns the exit code. It reads the Docker secrets
// from secrets.
func run(ctx context.Context, args []string, secrets fs.FS, stdout, stderr io.Writer) int {
	logger := slog.New(slog.NewTextHandler(stderr, nil))

	err := command(logger, secrets, stdout, stderr).Run(ctx, args)
	if err == nil {
		return exitOK
	}

	logger.Error("The run failed", "error", err)

	switch {
	case errors.Is(err, syncer.ErrSafetyStop):
		return exitSafetyStop
	case errors.Is(err, syncer.ErrIncomplete):
		return exitIncomplete
	default:
		return exitError
	}
}

func command(logger *slog.Logger, secrets fs.FS, stdout, stderr io.Writer) *cli.Command {
	return &cli.Command{
		Name:      "ms-google-contacts",
		Copyright: "MIT License, run `ms-google-contacts license` to view",
		Usage:     "Sync contacts from Medlemsservice to Google Workspace",
		Version:   version,
		Writer:    stdout,
		ErrWriter: stderr,
		// The caller handles the errors and sets the exit code.
		ExitErrHandler: func(context.Context, *cli.Command, error) {},
		Before: func(ctx context.Context, _ *cli.Command) (context.Context, error) {
			info, _ := debug.ReadBuildInfo()
			logger.Info("Starting", "version", version, "sha", revision(info))

			return ctx, nil
		},
		Commands: []*cli.Command{
			{
				Name:  "sync",
				Usage: "Make the shared contacts in Google match Medlemsservice",
				Description: "The command owns the whole list of shared contacts.\n" +
					"It deletes all shared contacts that are not in Medlemsservice.\n\n" +
					"The password comes from the Docker secret " + passwordSecret + ". Without Docker, set the password\n" +
					"in MS_PASSWORD, or the path of a file with the password in MS_PASSWORD_FILE.",
				Flags:        append(googleFlags(), syncFlags()...),
				ArgValidator: refuseArguments,
				Action: func(ctx context.Context, cmd *cli.Command) error {
					return runSync(ctx, cmd, secrets, logger, stdout)
				},
			},
			{
				Name:         "export",
				Usage:        "Write all shared contacts in Google as XML, for a backup",
				Flags:        googleFlags(),
				ArgValidator: refuseArguments,
				Action: func(ctx context.Context, cmd *cli.Command) error {
					return runExport(ctx, cmd, secrets, stdout)
				},
			},
			{
				Name:         "license",
				Usage:        "View the license",
				ArgValidator: refuseArguments,
				Action: func(context.Context, *cli.Command) error {
					_, err := io.WriteString(stdout, license)
					if err != nil {
						return fmt.Errorf("printing the license: %w", err)
					}

					return nil
				},
			},
		},
	}
}

// revision returns the SHA of the commit that the program was built from. Go
// adds it to the build info when it builds in a Git checkout.
func revision(info *debug.BuildInfo) string {
	sha, suffix := "unknown", ""

	if info == nil {
		return sha
	}

	for _, setting := range info.Settings {
		switch {
		case setting.Key == "vcs.revision":
			sha = setting.Value
		case setting.Key == "vcs.modified" && setting.Value == "true":
			suffix = "-dirty"
		}
	}

	return sha + suffix
}

// refuseArguments stops a command such as "sync dry-run", which is missing
// the dashes. The CLI library ignores such arguments, so it would be a real
// sync.
func refuseArguments(_ context.Context, cmd *cli.Command) error {
	if cmd.Args().Present() {
		return fmt.Errorf("%w: %q", errArgument, cmd.Args().First())
	}

	return nil
}

func googleFlags() []cli.Flag {
	return []cli.Flag{
		&cli.StringFlag{
			Name:     "google-domain",
			Usage:    "The Google Workspace `domain`",
			Sources:  cli.EnvVars("GOOGLE_DOMAIN"),
			Required: true,
		},
		&cli.StringFlag{
			Name:      "google-service-account-file",
			Usage:     "The JSON key `file` of the service account, if it is not in the Docker secret " + serviceAccountSecret,
			Sources:   cli.EnvVars("GOOGLE_SERVICE_ACCOUNT_FILE"),
			TakesFile: true,
		},
		&cli.StringFlag{
			Name:     "google-subject",
			Usage:    "The `email` address of the administrator to act as",
			Sources:  cli.EnvVars("GOOGLE_SUBJECT"),
			Required: true,
		},
		&cli.StringFlag{
			Name:   "google-url",
			Usage:  "The Google `URL`, for tests",
			Value:  sharedcontacts.DefaultURL,
			Hidden: true,
		},
		&cli.DurationFlag{
			Name:    "timeout",
			Usage:   "The maximum `duration` of the run",
			Value:   defaultTimeout,
			Sources: cli.EnvVars("TIMEOUT"),
		},
	}
}

// defaultFunctions has the names of the functions as in Medlemsservice. A *
// matches any text.
func defaultFunctions() []string {
	return []string{
		"Afdelingsleder", "Afdelingsassistent", "Gruppeleder", "Gruppeassistent", "Gruppekasserer",
		"Enhedsmedlemskab", "Udvalgsmedlem", "*bestyrelse*", "*revisor*",
	}
}

func syncFlags() []cli.Flag {
	names := make([]string, 0, len(contact.Fields()))
	for _, field := range contact.Fields() {
		names = append(names, string(field))
	}

	return []cli.Flag{
		&cli.StringFlag{
			Name:    "ms-url",
			Usage:   "The Medlemsservice `URL`",
			Value:   "https://medlem.dds.dk",
			Sources: cli.EnvVars("MS_URL"),
		},
		&cli.StringFlag{
			Name:    "ms-database",
			Usage:   "The Medlemsservice database `name`",
			Value:   "dds",
			Sources: cli.EnvVars("MS_DATABASE"),
		},
		&cli.StringFlag{
			Name:     "ms-username",
			Usage:    "The Medlemsservice `username`",
			Sources:  cli.EnvVars("MS_USERNAME"),
			Required: true,
		},
		&cli.StringSliceFlag{
			Name:    "exclude-fields",
			Usage:   "The `fields` to leave out, separated by commas: " + strings.Join(names, ", "),
			Sources: cli.EnvVars("EXCLUDE_FIELDS"),
		},
		&cli.StringSliceFlag{
			Name:    "functions",
			Usage:   "The `names` of the functions to copy, separated by commas, where * matches any text",
			Value:   defaultFunctions(),
			Sources: cli.EnvVars(functionsVariable),
		},
		&cli.IntFlag{
			Name:    "max-delete-percent",
			Usage:   "Stop if the run would delete more than this `percent` of the contacts in Google",
			Value:   defaultMaxDeletePercent,
			Sources: cli.EnvVars("MAX_DELETE_PERCENT"),
			Validator: func(value int) error {
				if value < 0 || value > maxPercent {
					return errPercent
				}

				return nil
			},
		},
		&cli.BoolFlag{
			Name:  "dry-run",
			Usage: "Print the changes, with names, and do not make them",
		},
	}
}

func runExport(ctx context.Context, cmd *cli.Command, secrets fs.FS, stdout io.Writer) error {
	ctx, cancel := context.WithTimeout(ctx, cmd.Duration("timeout"))
	defer cancel()

	client, err := googleClient(ctx, cmd, secrets)
	if err != nil {
		return err
	}

	err = client.Export(ctx, stdout)
	if err != nil {
		return fmt.Errorf("exporting: %w", err)
	}

	return nil
}

func runSync(
	ctx context.Context, cmd *cli.Command, secrets fs.FS, logger *slog.Logger, stdout io.Writer,
) error {
	ctx, cancel := context.WithTimeout(ctx, cmd.Duration("timeout"))
	defer cancel()

	excluded, err := contact.ParseFields(cmd.StringSlice("exclude-fields"))
	if err != nil {
		return fmt.Errorf("reading --exclude-fields: %w", err)
	}

	client, err := googleClient(ctx, cmd, secrets)
	if err != nil {
		return err
	}

	wanted, err := wantedContacts(ctx, cmd, secrets, excluded, logger)
	if err != nil {
		return err
	}

	existing, err := client.List(ctx)
	if err != nil {
		return fmt.Errorf("listing: %w", err)
	}

	plan := syncer.NewPlan(wanted, existing)
	dryRun := cmd.Bool("dry-run")

	logger.Info("Compared the contacts",
		"medlemsservice", len(wanted), "google", len(existing),
		"create", plan.Creates, "update", plan.Updates, "delete", plan.Deletes, "unchanged", plan.Unchanged,
		"dry_run", dryRun)

	if dryRun {
		err = plan.Print(stdout)
		if err != nil {
			return fmt.Errorf("dry run: %w", err)
		}
	}

	// A dry run also reports the safety stop, so you know what to expect.
	err = plan.Check(cmd.Int("max-delete-percent"))
	if err != nil {
		return fmt.Errorf("nothing was changed: %w", err)
	}

	if dryRun {
		return nil
	}

	err = plan.Apply(ctx, client, logger)
	if err != nil {
		return fmt.Errorf("syncing: %w", err)
	}

	logger.Info("The sync is done")

	return nil
}

// wantedContacts reads the contacts from Medlemsservice and prepares them
// for Google.
func wantedContacts(
	ctx context.Context, cmd *cli.Command, secrets fs.FS, excluded []contact.Field, logger *slog.Logger,
) ([]contact.Contact, error) {
	password, err := password(secrets)
	if err != nil {
		return nil, err
	}

	profiles, err := ms.Contacts(ctx, ms.Config{
		URL:      cmd.String("ms-url"),
		Database: cmd.String("ms-database"),
		Username: cmd.String("ms-username"),
		Password: password,
	}, ms.Options{
		Relations: !slices.Contains(excluded, contact.FieldRelations),
		Functions: functionNames(cmd, excluded),
	}, logger)
	if err != nil {
		return nil, fmt.Errorf("reading contacts: %w", err)
	}

	contacts := contact.Merge(profiles)
	withNotes := 0

	for i := range contacts {
		fitted, shortened := contacts[i].Without(excluded).Fit()
		if shortened {
			logger.Warn("Shortened a contact that was too large for Google", "partner_id", fitted.PartnerID)
		}

		if fitted.Notes() != "" {
			withNotes++
		}

		contacts[i] = fitted
	}

	if withNotes > 0 {
		logger.Warn("Some relations have no label that we know, so they go in the notes", "contacts", withNotes)
	}

	return contacts, nil
}

// functionNames returns the names of the functions to copy, without empty
// names. It returns none if the functions are excluded.
//
// The CLI library ignores an empty environment variable and uses the default.
// For us, an empty list means no functions.
func functionNames(cmd *cli.Command, excluded []contact.Field) []string {
	names := []string{}

	if slices.Contains(excluded, contact.FieldFunctions) {
		return names
	}

	if _, found := os.LookupEnv(functionsVariable); found && !cmd.IsSet("functions") {
		return names
	}

	for _, name := range cmd.StringSlice("functions") {
		name = strings.TrimSpace(name)
		if name != "" {
			names = append(names, name)
		}
	}

	return names
}

func googleClient(ctx context.Context, cmd *cli.Command, secrets fs.FS) (*sharedcontacts.Client, error) {
	key, err := readSecret(secrets, serviceAccountSecret,
		"--google-service-account-file", cmd.String("google-service-account-file"))
	if err != nil {
		return nil, err
	}

	httpClient, err := sharedcontacts.NewHTTPClient(ctx, key, cmd.String("google-subject"))
	if err != nil {
		return nil, fmt.Errorf("logging in to Google: %w", err)
	}

	client, err := sharedcontacts.New(httpClient, cmd.String("google-url"), cmd.String("google-domain"))
	if err != nil {
		return nil, fmt.Errorf("creating the Google client: %w", err)
	}

	return client, nil
}

// password returns the password for Medlemsservice. It is not a flag,
// because other users of the computer can see the flags of a process.
func password(secrets fs.FS) (dockersecrets.Secret, error) {
	if value := os.Getenv("MS_PASSWORD"); value != "" {
		return dockersecrets.New(value), nil
	}

	return readSecret(secrets, passwordSecret, "MS_PASSWORD_FILE", os.Getenv("MS_PASSWORD_FILE"))
}

// readSecret reads a secret from the file at the path. If there is no path,
// it reads the Docker secret with the name. The setting is what the user can
// set to choose the path.
func readSecret(secrets fs.FS, name, setting, path string) (dockersecrets.Secret, error) {
	if path == "" {
		secret, err := dockersecrets.ReadFS(secrets, name)
		if errors.Is(err, fs.ErrNotExist) {
			return secret, fmt.Errorf("set %s or add the Docker secret %q: %w", setting, name, err)
		}

		if err != nil {
			return secret, fmt.Errorf("%s is not set: %w", setting, err)
		}

		return secret, nil
	}

	content, err := os.ReadFile(path) //nolint:gosec // The user chooses the file.
	if err != nil {
		return dockersecrets.Secret{}, fmt.Errorf("reading %s: %w", setting, err)
	}

	secret := dockersecrets.New(string(content))
	if secret.Reveal() == "" {
		return dockersecrets.Secret{}, fmt.Errorf("reading %s: %w", setting, dockersecrets.ErrEmpty)
	}

	return secret, nil
}
