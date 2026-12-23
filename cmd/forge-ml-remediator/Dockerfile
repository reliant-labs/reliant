# The ML remediation executor's image, ghcr.io/reliant-labs/forge-ml-remediator
# (docs/proposals/ml-remediation.md §2.2; docs/releasing.md, "The ML remediation
# executor image").
#
# Built by scripts/build-ml-remediator-image.sh, never by hand: the script
# cross-compiles the static binary for each platform (CGO off, the way
# scripts/build-release-assets.sh builds forge) into a context holding only
# bin/<arch>/forge-ml-remediator, so the image is the binary on distroless
# static and nothing else. Non-root (65532, distroless's nonroot user); the
# Deployment forge renders also sets a read-only root filesystem.
FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab

ARG TARGETARCH
COPY bin/${TARGETARCH}/forge-ml-remediator /forge-ml-remediator

USER 65532:65532
ENTRYPOINT ["/forge-ml-remediator"]
