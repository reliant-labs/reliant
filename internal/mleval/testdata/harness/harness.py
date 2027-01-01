#!/usr/bin/env python3
"""Reference eval harness for `forge ml eval run` (forge.eval-results/v1).

Calls an OpenAI-compatible completions endpoint once per item of a tiny
JSONL dataset and scores exact match (the expected answer is a prefix of the
stripped completion, case-insensitive). Standard library only, no paid API:
point it at a local vLLM (e.g. CPU vLLM serving facebook/opt-125m).

Inputs, as `forge ml eval run` sets them:
  FORGE_EVAL_ENDPOINT      base URL, e.g. http://opt.models:8000/v1
  FORGE_EVAL_MODEL         model name to request (default: the endpoint's first model)
  FORGE_EVAL_MODEL_DIGEST  recorded in the header
  FORGE_EVAL_SET_DIGEST    recorded in the header (default: sha256 of the dataset)
  FORGE_EVAL_SUITE         recorded in the header
  EVAL_DATASET             dataset path (default: dataset.jsonl beside this file)

Each dataset line: {"item_id": "...", "prompt": "...", "answer": "...", "segments": [...]}.
Output: the results JSONL on stdout between the forge result markers.
"""

import hashlib
import json
import os
import sys
import urllib.request

BEGIN = "=== FORGE-EVAL-RESULTS BEGIN ==="
END = "=== FORGE-EVAL-RESULTS END ==="


def post(url, body, timeout=120):
    req = urllib.request.Request(url, data=json.dumps(body).encode(), headers={"Content-Type": "application/json"})
    with urllib.request.urlopen(req, timeout=timeout) as resp:
        return json.load(resp)


def first_model(base):
    with urllib.request.urlopen(base + "/models", timeout=30) as resp:
        return json.load(resp)["data"][0]["id"]


def main():
    base = os.environ["FORGE_EVAL_ENDPOINT"].rstrip("/")
    path = os.environ.get("EVAL_DATASET") or os.path.join(os.path.dirname(os.path.abspath(__file__)), "dataset.jsonl")
    raw = open(path, "rb").read()
    digest = os.environ.get("FORGE_EVAL_SET_DIGEST") or "sha256:" + hashlib.sha256(raw).hexdigest()
    model = os.environ.get("FORGE_EVAL_MODEL") or first_model(base)

    lines = [json.dumps({
        "schema": "forge.eval-results/v1",
        "suite": os.environ.get("FORGE_EVAL_SUITE", ""),
        "eval_set_digest": digest,
        "model_digest": os.environ.get("FORGE_EVAL_MODEL_DIGEST", ""),
        "model": model,
        "endpoint": base,
    })]
    for line in raw.decode().splitlines():
        if not line.strip():
            continue
        item = json.loads(line)
        out = post(base + "/completions", {
            "model": model, "prompt": item["prompt"], "max_tokens": 8, "temperature": 0,
        })
        text = out["choices"][0]["text"].strip()
        hit = 1 if text.lower().startswith(item["answer"].lower()) else 0
        lines.append(json.dumps({
            "item_id": item["item_id"],
            "segments": item.get("segments", []),
            "metrics": {"exact_match": hit},
            "output": text,
            "expected": item["answer"],
        }))
        print(f"{item['item_id']}: {'right' if hit else 'wrong'}", file=sys.stderr)

    print(BEGIN)
    print("\n".join(lines))
    print(END)


if __name__ == "__main__":
    main()
