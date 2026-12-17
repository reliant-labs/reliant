# NATS for the disposable auth-canary env (deploy/kcl/auth-canary/main.k).
# Reliant Cloud pulls only from the org's own registry, so the upstream image
# is rebuilt into it unchanged. JetStream lives in the pod's /tmp: the canary
# keeps no stream across a restart.
FROM nats:2.15.3-alpine@sha256:558394a23dd3c36f2d3a64b51865fd09908010e80a542cea5e75c2af543ed62a
USER 65532:65532
ENTRYPOINT ["nats-server"]
CMD ["--jetstream", "--store_dir", "/tmp/jetstream", "--port", "4222"]
