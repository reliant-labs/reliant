FROM python:3.12-slim
COPY harness.py dataset.jsonl /harness/
USER 65532
ENTRYPOINT ["python3", "/harness/harness.py"]
