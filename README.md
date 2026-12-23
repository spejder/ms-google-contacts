# Sync contacts from Medlemsservice to Google Workspace

This tool copies your contacts from Medlemsservice to a Google Workspace
domain. They become shared external contacts, which all users in the domain can
find in Google Contacts and in the address fields of Gmail.

The tool runs once and exits. Use cron or systemd to run it each day.

> [!WARNING]
> All users in the domain can see all the contacts. The contacts include
> birthdays, addresses and relations, also for children. If some users must not
> see this data, use `--exclude-fields` or do not use this tool.
>
> The tool owns the whole list of shared contacts in the domain. It deletes all
> shared contacts that are not in Medlemsservice. It does not touch the personal
> contacts of the users.

## What the tool copies

The tool copies all active profiles that your Medlemsservice user has access to
contact information for. If a person has several profiles, the tool makes one
contact.

A contact gets the name, scout name, birthday, email address, phone numbers,
postal address, organizations, member number, functions and relations, such as
the parents of a child. The member number is a field with the label
"Medlemsnummer". If the tool cannot find the label of a relation, it writes the
relation in the notes and writes a warning to the log. The tool also writes a
warning if it leaves out relations that your user does not have access to.

Each function is a field with the function as the label and the unit as the
value. If a person has the same function in two units, the contact gets two
fields with the same label. If a person has several functions in the same unit,
the contact gets one field with all the functions in the label, for example
"Gruppeleder, Leder i Bestyrelsen". The reason is that the Contacts app on
Android shows only one of the fields with the same value.

The tool copies only these functions, and you can change the list with
`--functions`:

- Afdelingsleder
- Afdelingsassistent
- Gruppeleder
- Gruppeassistent
- Gruppekasserer
- Enhedsmedlemskab
- Udvalgsmedlem
- All functions with "bestyrelse" in the name
- All functions with "revisor" in the name

Google allows 2 KB of data in a contact. If a contact is too large, the tool
leaves out the last relations and writes a warning to the log. If that is not
enough, it also leaves out organizations and then functions.

Leaders who also have an account in the domain show up twice in Google.

## Set up Google

You must be a super administrator of the Google Workspace domain.

1. Create a project in the [Google Cloud console](https://console.cloud.google.com/).
2. Enable the
   [Contacts API](https://console.cloud.google.com/apis/library/contacts.googleapis.com)
   in the project. Ignore the notice that tells you to migrate to the People
   API. See [Why not the People API](#why-not-the-people-api).
3. Create a service account in the project, and download a JSON key for it.
4. Copy the client ID of the service account.
5. Open the [Admin console](https://admin.google.com/), and go to
   Security > Access and data control > API controls > Manage Domain Wide
   Delegation.
6. Add the client ID with the scope `https://www.google.com/m8/feeds`.
7. Go to Directory > Directory settings > Sharing settings > Contact sharing.
   Turn on "Enable contact sharing", and select "Show both domain profiles and
   domain shared contacts".
8. On the same page, open "Workspace resource type visibility", and make sure
   that "Domain shared contacts" is on.

Contact sharing also lets the users find the profiles of each other. See
[Google's help page](https://knowledge.workspace.google.com/admin/users/turn-directory-on-or-off).

If you already use [msml](https://github.com/spejder/msml) with a service
account, you can use the same account. Do step 2, and add the
scope to its scopes in step 6.

The key gives access to the contacts in the domain. Make sure that only the
tool can read it.

Google can take up to 24 hours to use a change in the Admin console.

## Run the tool

You need Docker with Docker Compose. Make the folder `/etc/ms-google-contacts`,
and put these files in it:

| File | Content |
| --- | --- |
| `compose.yml` | The Compose file below, with your own values |
| `ms_password` | The password for Medlemsservice |
| `google_service_account.json` | The key of the service account |

`/etc/ms-google-contacts/compose.yml`:

```yaml
name: ms-google-contacts

services:
  contacts:
    image: ghcr.io/spejder/ms-google-contacts:latest
    environment:
      MS_USERNAME: "123456"
      GOOGLE_DOMAIN: example.com
      GOOGLE_SUBJECT: admin@example.com
    secrets:
      - ms_password
      - google_service_account
    network_mode: bridge
    read_only: true
    cap_drop:
      - ALL
    security_opt:
      - no-new-privileges:true

secrets:
  ms_password:
    file: ./ms_password
  google_service_account:
    file: ./google_service_account.json
```

Change the three values in `environment`. You can add more
[settings](#settings) there.

Compose shows the two secret files to the container in `/run/secrets`, where the
tool looks for them. The secrets are not in the environment, so
`docker inspect` does not show them.

The container runs as user 65532. Make sure that only this user can read the
secrets:

```shell
cd /etc/ms-google-contacts
chown 65532 ms_password google_service_account.json
chmod 400 ms_password google_service_account.json
```

### The first run

Run these commands in `/etc/ms-google-contacts`. The backup has personal data, so
`umask` makes sure that only you can read it. Move it to a safe place.

1. Save the shared contacts that are in the domain now:

   ```shell
   (umask 077 && docker compose run --rm contacts export > backup.xml)
   ```

2. Look at the changes that the tool wants to make:

   ```shell
   docker compose run --rm contacts sync --dry-run
   ```

3. Make the changes:

   ```shell
   docker compose run --rm contacts sync
   ```

If the domain already has other shared contacts, the tool can stop with a
safety stop. If you want to delete those contacts, add
`--max-delete-percent 100` to this one run.

The tool cannot restore a backup. Google can take up to 24 hours to show the
changes to the users.

### Each day with cron

```crontab
15 4 * * * root docker compose -f /etc/ms-google-contacts/compose.yml --progress quiet run --rm contacts sync
```

Do not use `--dry-run` or `export` in cron. Their output has personal data, and
cron can send it by mail. The log of a normal run has only the version of the
tool, counts, and IDs.

### Each day with systemd

`/etc/systemd/system/ms-google-contacts.service`:

```ini
[Unit]
Description=Sync contacts from Medlemsservice to Google Workspace
Wants=network-online.target
After=network-online.target docker.service

[Service]
Type=oneshot
ExecStart=/usr/bin/docker compose -f /etc/ms-google-contacts/compose.yml --progress quiet run --rm contacts sync
```

`/etc/systemd/system/ms-google-contacts.timer`:

```ini
[Unit]
Description=Sync contacts from Medlemsservice to Google Workspace each day

[Timer]
OnCalendar=*-*-* 04:15
RandomizedDelaySec=30m
Persistent=true

[Install]
WantedBy=timers.target
```

### Get a new version

```shell
docker compose -f /etc/ms-google-contacts/compose.yml pull
```

## Settings

Each setting is a flag and an environment variable. The flag wins.

The tool reads the password from the Docker secret `ms_password`, and the key of
the service account from the Docker secret `google_service_account`. If you run
the tool without Docker, use the settings in the table. These settings win over
the Docker secrets.

| Flag | Environment variable | Default |
| --- | --- | --- |
| `--ms-url` | `MS_URL` | `https://medlem.dds.dk` |
| `--ms-database` | `MS_DATABASE` | `dds` |
| `--ms-username` | `MS_USERNAME` | Required for `sync` |
| No flag | `MS_PASSWORD` or `MS_PASSWORD_FILE` | See above |
| `--google-domain` | `GOOGLE_DOMAIN` | Required |
| `--google-service-account-file` | `GOOGLE_SERVICE_ACCOUNT_FILE` | See above |
| `--google-subject` | `GOOGLE_SUBJECT` | Required |
| `--exclude-fields` | `EXCLUDE_FIELDS` | None |
| `--functions` | `FUNCTIONS` | See below |
| `--max-delete-percent` | `MAX_DELETE_PERCENT` | `20` |
| `--timeout` | `TIMEOUT` | `15m` |
| `--dry-run` | None | Off |

`--google-subject` is the email address of an administrator. The service account
acts as this user.

`--exclude-fields` is a list with commas between the names. The names are
`address`, `birthday`, `email`, `functions`, `member-number`, `organization`,
`phone`, `relations` and `scout-name`. It takes a long time for Medlemsservice
to find the relations, so a run is faster without them.

`--functions` is a list with commas between the names. It replaces the
[default list](#what-the-tool-copies). Write the names as they are in
Medlemsservice. Upper and lower case are the same. A `*` matches any text, so
`*bestyrelse*` matches all names with "bestyrelse" in them. If no contact has one
of the functions, the tool writes the name of the function to the log. If the
list is empty, the tool copies no functions. This is the default:

```text
Afdelingsleder,Afdelingsassistent,Gruppeleder,Gruppeassistent,Gruppekasserer,Enhedsmedlemskab,Udvalgsmedlem,*bestyrelse*,*revisor*
```

## Safety stop

The tool stops before it makes changes in these two cases:

- Medlemsservice returned no people.
- The run would delete more than 20 percent of the contacts in Google. Change
  the limit with `--max-delete-percent`. Extra contacts for the same person do not
  count.

This protects the contacts if the Medlemsservice user loses access, or if
someone selects another organization for that user. The tool always reads the
organization that is active for the user. Use a separate Medlemsservice user
for the tool if you can.

## Exit codes

| Code | Meaning |
| --- | --- |
| `0` | Success |
| `1` | Error. The tool possibly made some of the changes. |
| `2` | Safety stop. The tool made no changes. |
| `3` | Google refused some of the changes. The log has the IDs. |

After an error, run the tool again. It continues with the changes that are left.

## Why not the People API

The People API can read shared external contacts, but it cannot change them. The
tool uses the
[Domain Shared Contacts API](https://developers.google.com/workspace/admin/domain-shared-contacts/overview).

The Google Cloud console shows a notice that the Contacts API is no longer
developed. Google turned off the part for personal contacts in January 2022. The
[migration guide](https://developers.google.com/people/contacts-api-migration)
says that the change does not affect the Domain Shared Contacts API.

> [!NOTE]
> This tool is made for [DDS's Medlemsservice](https://medlem.dds.dk).
