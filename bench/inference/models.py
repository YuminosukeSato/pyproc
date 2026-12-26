"""Deterministic synthetic training sets and a direct-Python inference oracle."""

import argparse
import hashlib
import json
import os
from pathlib import Path
from time import perf_counter_ns
from typing import Any

os.environ["OMP_NUM_THREADS"] = "1"
os.environ["OPENBLAS_NUM_THREADS"] = "1"
os.environ["MKL_NUM_THREADS"] = "1"

import joblib
import numpy as np
from sklearn.ensemble import HistGradientBoostingClassifier
from sklearn.feature_extraction.text import TfidfVectorizer
from sklearn.linear_model import LogisticRegression
from sklearn.pipeline import make_pipeline

Data = dict[str, Any]
CATEGORIES = (
    "billing access shipping export search storage dashboard integration".split()
)
PRIORITIES = "routine urgent critical".split()


def tickets(n: int, rng: np.random.Generator) -> list[Data]:
    """Create new tickets with shared numbers across five tenants."""
    lengths = rng.permutation(np.resize([512] * 14 + [2048] * 5 + [8192], n))
    inputs = []
    for i, length in enumerate(lengths):
        category = str(rng.choice(CATEGORIES))
        urgency = str(rng.choice(PRIORITIES))
        symptom = rng.choice(["missing", "offline", "disabled", "slow", "delayed"])
        deadline = rng.choice(["today", "tomorrow", "next week"])
        action = rng.choice(["view", "update", "restore", "configure"])
        scope = rng.choice(["branch", "team", "company", "one user"])
        sentence = (
            f"Please {action} my {category} settings by {deadline}. "
            f"The {category} page is {symptom}. Impact for {scope} is {urgency}. "
        )
        inputs.append(
            {
                "tenant": i % 5 + 1,
                "ticket": i // 5 + 1,
                "text": (sentence * (1 + length // len(sentence)))[:length],
                "labels": [category, urgency],
            }
        )
    return inputs


def train_a(n: int, rng: np.random.Generator) -> Data:
    """Fit independent category and urgency pipelines."""
    data = tickets(n, rng)
    models = []
    for i in range(2):
        model = make_pipeline(TfidfVectorizer(), LogisticRegression(random_state=42))
        model.fit([r["text"] for r in data], [r["labels"][i] for r in data])
        models.append(model)
    return {"models": models, "workload": "A"}


def features(bundle: Data, users: np.ndarray, items: np.ndarray) -> np.ndarray:
    """Join 16 user features and 16 product features per candidate."""
    return np.hstack((bundle["users"][users], bundle["products"][items]))


def train_b(n: int, rng: np.random.Generator) -> Data:
    """Fit two gradient boosters on synthetic user and product pairs."""
    bundle = {
        "users": rng.normal(size=(5000, 16)),
        "products": rng.normal(size=(10000, 16)),
        "models": [],
        "workload": "B",
    }
    x = features(bundle, rng.integers(5000, size=n), rng.integers(10000, size=n))
    affinity = np.sum(x[:, :16] * x[:, 16:], axis=1) / 4
    for target in (affinity + x[:, 1] + x[:, 17], affinity + x[:, 6] - x[:, 20]):
        model = HistGradientBoostingClassifier(random_state=42, max_iter=40)
        model.fit(x, target + rng.normal(size=n) > 0)
        bundle["models"].append(model)
    return bundle


def score(bundle: Data, index: int, data: Data) -> Data:
    """Run one requested model for a ticket or the full candidate batch."""
    model = bundle["models"][index]
    if bundle["workload"] == "A":
        scores = model.predict_proba([data["text"]])[0]
        return {
            "label": str(model.classes_[scores.argmax()]),
            "scores": scores.tolist(),
        }
    items = np.asarray(data["items"]) - 1
    users = np.full(items.size, data["user"] - 1)
    scores = model.predict_proba(features(bundle, users, items))[:, 1]
    return {"scores": scores.tolist()}


def reference(bundle: Data, data: Data) -> Data:
    """Compute expected model outputs and both top tens outside the API."""
    predictions = [score(bundle, i, data) for i in range(2)]
    row = {"input": data, "expected": predictions}
    if bundle["workload"] == "B":
        items = np.array(data["items"])
        for count in (1, 2):
            totals = np.mean([p["scores"] for p in predictions[:count]], axis=0)
            row[f"top{count}"] = items[np.lexsort((items, -totals))[:10]].tolist()
    return row


def digest(path: Path) -> str:
    """Compute an artifact fingerprint."""
    return hashlib.sha256(path.read_bytes()).hexdigest()


def generate(root: Path, workload: str, train: int, size: int, candidates: int) -> None:
    """Write a fresh bundle, independent JSONL answers and run metadata."""
    root.mkdir(parents=True, exist_ok=False)
    rng = np.random.default_rng(42)
    bundle = (train_a if workload == "A" else train_b)(train, rng)
    model = root / "model.joblib"
    joblib.dump(bundle, model)
    version = digest(model)
    rows = root / "rows.jsonl"
    elapsed = 0
    with rows.open("w", encoding="utf-8") as out:
        if workload == "A":
            inputs = tickets(size, rng)
        else:
            inputs = (
                {
                    "user": int(rng.integers(1, 5001)),
                    "items": (
                        rng.choice(10000, candidates, replace=False) + 1
                    ).tolist(),
                }
                for _ in range(size)
            )
        for data in inputs:
            data.pop("labels", None)
            start = perf_counter_ns()
            row = reference(bundle, data)
            elapsed += perf_counter_ns() - start
            out.write(
                json.dumps({**row, "version": version}, separators=(",", ":")) + "\n"
            )
    metadata = {
        "workload": workload,
        "train": train,
        "size": size,
        "seed": 42,
        "model_sha256": version,
        "rows_sha256": digest(rows),
        "direct_ns": elapsed,
    }
    (root / "manifest.json").write_text(json.dumps(metadata, indent=2) + "\n")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("workload", choices=["A", "B"])
    parser.add_argument("root", type=Path)
    parser.add_argument("--train", type=int, default=50000)
    parser.add_argument("--size", type=int, default=10000)
    parser.add_argument("--candidates", type=int, choices=[10, 50, 200], default=50)
    args = parser.parse_args()
    if args.train < 100 or args.size < 1:
        parser.error("require at least 100 training and one evaluation example")
    generate(**vars(args))
