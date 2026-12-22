# Contributing

## Developer Certificate of Origin

```text
Version 1.1

Copyright (C) 2004, 2006 The Linux Foundation and its contributors.
1 Letterman Drive
Suite D4700
San Francisco, CA, 94129

Everyone is permitted to copy and distribute verbatim copies of this
license document, but changing it is not allowed.


Developer's Certificate of Origin 1.1

By making a contribution to this project, I certify that:

(a) The contribution was created in whole or in part by me and I
    have the right to submit it under the open source license
    indicated in the file; or

(b) The contribution is based upon previous work that, to the best
    of my knowledge, is covered under an appropriate open source
    license and I have the right under that license to submit that
    work with modifications, whether created in whole or in part
    by me, under the same open source license (unless I am
    permitted to submit under a different license), as indicated
    in the file; or

(c) The contribution was provided directly to me by some other
    person who certified (a), (b) or (c) and I have not modified
    it.

(d) I understand and agree that this project and the contribution
    are public and that a record of the contribution (including all
    personal information I submit with it, including my sign-off) is
    maintained indefinitely and may be redistributed consistent with
    this project or the open source license(s) involved.
```

## Tests

Run the tests:

```console
go test ./...
```

The normal tests use fake servers. The live test uses the real Google API. It
creates, updates and deletes two made-up contacts with the family name
Testklump. It does not change other contacts.

Set `GOOGLE_DOMAIN`, `GOOGLE_SUBJECT` and `GOOGLE_SERVICE_ACCOUNT_FILE`. Use an
absolute path for the key file, because Go runs the test in the folder of the
package. Then run the live test:

```console
go test -tags live -run TestLive -v ./internal/sharedcontacts
```

To see the contacts in Google Contacts, set `LIVE_KEEP=1`. Google can take up
to 24 hours to show them. Do not run `sync` while you wait, because it deletes
the two contacts. Run the test again without `LIVE_KEEP` to delete them.
