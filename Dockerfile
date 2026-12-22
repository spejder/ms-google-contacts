FROM scratch

ARG TARGETPLATFORM
COPY $TARGETPLATFORM/ms-google-contacts /ms-google-contacts

# The paths that compose.yml mounts the secrets on. They are not secrets.
# hadolint ignore=DL3064
ENV MS_PASSWORD_FILE=/run/secrets/ms_password \
    GOOGLE_SERVICE_ACCOUNT_FILE=/run/secrets/google_service_account

USER 65532:65532

ENTRYPOINT ["/ms-google-contacts"]
