# A KServe modelcar: the model files under /models, plus the sh, ln and sleep
# KServe's modelcar sidecar runs. Readable by uid 1010 (uidModelcar).
FROM busybox:1.37
COPY --chown=1010:1010 models /models
USER 1010
