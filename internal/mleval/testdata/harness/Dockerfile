# The reference eval harness as an image for `forge ml eval run`:
#   docker build -t eval-harness internal/mleval/testdata/harness
FROM python:3.12-slim
COPY harness.py dataset.jsonl /harness/
USER 65532
ENTRYPOINT ["python3", "/harness/harness.py"]
