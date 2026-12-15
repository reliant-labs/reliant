# The Temporal dev server for the disposable auth-canary env
# (deploy/kcl/auth-canary/main.k), rebuilt into the org's registry because
# Reliant Cloud pulls from nowhere else. In-memory persistence: the canary
# rehearses sign-in, not workflows, and keeps no history across a restart.
# USER and HOME are set because the server resolves the current user at boot
# and the image's named user is not numeric.
FROM temporalio/temporal:1.10.2@sha256:ab03d4a30532dab7c630599232e4c85b860e8bc874e0d3cb839855d7c373ac00
USER 65532:65532
ENV HOME=/tmp USER=temporal
ENTRYPOINT ["temporal"]
CMD ["server", "start-dev", "--ip", "0.0.0.0", "--port", "7233", "--headless", "--namespace", "reliant", "--log-level", "warn"]
