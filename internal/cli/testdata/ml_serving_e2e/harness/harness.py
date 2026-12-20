#!/usr/bin/env python3
"""The ml-serving e2e's eval harness (forge.eval-results/v1).

Exact match against an OpenAI-compatible /v1/completions endpoint, one
request per dataset item, standard library only. An item the endpoint
refuses (a prompt longer than the served context) scores 0: a model that
cannot answer is wrong, and the run still completes.

Inputs are the ones `forge ml eval run` sets: FORGE_EVAL_ENDPOINT,
FORGE_EVAL_MODEL, FORGE_EVAL_MODEL_DIGEST, FORGE_EVAL_SET_DIGEST,
FORGE_EVAL_SUITE.
"""

import json
import os
import sys
import time
import urllib.error
import urllib.request

BEGIN = "=== FORGE-EVAL-RESULTS BEGIN ==="
END = "=== FORGE-EVAL-RESULTS END ==="


def complete(base, model, prompt):
    body = json.dumps({"model": model, "prompt": prompt, "max_tokens": 6, "temperature": 0}).encode()
    req = urllib.request.Request(base + "/completions", data=body, headers={"Content-Type": "application/json"})
    for attempt in range(5):
        try:
            with urllib.request.urlopen(req, timeout=300) as resp:
                return json.load(resp)["choices"][0]["text"], ""
        except urllib.error.HTTPError as e:
            # 4xx is the endpoint's answer (the prompt does not fit); never retried.
            if e.code < 500:
                return "", "HTTP %d" % e.code
            err = "HTTP %d" % e.code
        except (urllib.error.URLError, OSError) as e:
            err = str(e)
        time.sleep(2 * (attempt + 1))
    raise SystemExit("endpoint unreachable: " + err)


def main():
    base = os.environ["FORGE_EVAL_ENDPOINT"].rstrip("/")
    model = os.environ.get("FORGE_EVAL_MODEL") or "opt"
    out = [json.dumps({
        "schema": "forge.eval-results/v1",
        "suite": os.environ.get("FORGE_EVAL_SUITE", ""),
        "eval_set_digest": os.environ["FORGE_EVAL_SET_DIGEST"],
        "model_digest": os.environ.get("FORGE_EVAL_MODEL_DIGEST", ""),
        "model": model,
        "endpoint": base,
    })]
    with open(os.path.join(os.path.dirname(os.path.abspath(__file__)), "dataset.jsonl")) as f:
        for line in f:
            if not line.strip():
                continue
            item = json.loads(line)
            text, err = complete(base, model, item["prompt"])
            hit = 1 if text.strip().lower().startswith(item["answer"].lower()) else 0
            out.append(json.dumps({
                "item_id": item["item_id"], "segments": item["segments"],
                "metrics": {"exact_match": hit}, "output": text, "error": err,
            }))
            print("%s: %s %r %s" % (item["item_id"], "right" if hit else "wrong", text, err), file=sys.stderr)
    print(BEGIN)
    print("\n".join(out))
    print(END)


if __name__ == "__main__":
    main()
