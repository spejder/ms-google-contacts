FROM scratch

ARG TARGETPLATFORM
COPY $TARGETPLATFORM/ms-google-contacts /ms-google-contacts

USER 65532:65532

ENTRYPOINT ["/ms-google-contacts"]
