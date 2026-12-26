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


def generate_tickets(ticket_count: int, rng: np.random.Generator) -> list[Data]:
    """Create new tickets with shared numbers across five tenants."""
    text_lengths = rng.permutation(
        np.resize([512] * 14 + [2048] * 5 + [8192], ticket_count)
    )
    ticket_records = []
    for ticket_index, text_length in enumerate(text_lengths):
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
        ticket_records.append(
            {
                "tenant": ticket_index % 5 + 1,
                "ticket": ticket_index // 5 + 1,
                "text": (sentence * (1 + text_length // len(sentence)))[:text_length],
                "labels": [category, urgency],
            }
        )
    return ticket_records


def train_ticket_classifiers(training_size: int, rng: np.random.Generator) -> Data:
    """Fit independent category and urgency pipelines."""
    training_tickets = generate_tickets(training_size, rng)
    models = []
    for label_index in range(2):
        model = make_pipeline(TfidfVectorizer(), LogisticRegression(random_state=42))
        model.fit(
            [ticket["text"] for ticket in training_tickets],
            [ticket["labels"][label_index] for ticket in training_tickets],
        )
        models.append(model)
    return {"models": models, "workload": "A"}


def join_user_product_features(
    model_bundle: Data, user_indices: np.ndarray, product_indices: np.ndarray
) -> np.ndarray:
    """Join 16 user features and 16 product features per candidate."""
    return np.hstack(
        (model_bundle["users"][user_indices], model_bundle["products"][product_indices])
    )


def train_product_rankers(training_size: int, rng: np.random.Generator) -> Data:
    """Fit two gradient boosters on synthetic user and product pairs."""
    model_bundle = {
        "users": rng.normal(size=(5000, 16)),
        "products": rng.normal(size=(10000, 16)),
        "models": [],
        "workload": "B",
    }
    pair_features = join_user_product_features(
        model_bundle,
        rng.integers(5000, size=training_size),
        rng.integers(10000, size=training_size),
    )
    affinity = np.sum(pair_features[:, :16] * pair_features[:, 16:], axis=1) / 4
    for target_score in (
        affinity + pair_features[:, 1] + pair_features[:, 17],
        affinity + pair_features[:, 6] - pair_features[:, 20],
    ):
        model = HistGradientBoostingClassifier(random_state=42, max_iter=40)
        model.fit(pair_features, target_score + rng.normal(size=training_size) > 0)
        model_bundle["models"].append(model)
    return model_bundle


def score_model(model_bundle: Data, model_index: int, model_input: Data) -> Data:
    """Run one requested model for a ticket or the full candidate batch."""
    model = model_bundle["models"][model_index]
    if model_bundle["workload"] == "A":
        class_probabilities = model.predict_proba([model_input["text"]])[0]
        return {
            "label": str(model.classes_[class_probabilities.argmax()]),
            "scores": class_probabilities.tolist(),
        }
    product_indices = np.asarray(model_input["items"]) - 1
    user_indices = np.full(product_indices.size, model_input["user"] - 1)
    product_scores = model.predict_proba(
        join_user_product_features(model_bundle, user_indices, product_indices)
    )[:, 1]
    return {"scores": product_scores.tolist()}


def build_reference_case(model_bundle: Data, model_input: Data) -> Data:
    """Compute expected model outputs and both top tens outside the API."""
    predictions = [
        score_model(model_bundle, model_index, model_input) for model_index in range(2)
    ]
    fixture = {"input": model_input, "expected": predictions}
    if model_bundle["workload"] == "B":
        product_ids = np.array(model_input["items"])
        for model_count in (1, 2):
            mean_scores = np.mean(
                [prediction["scores"] for prediction in predictions[:model_count]],
                axis=0,
            )
            fixture[f"top{model_count}"] = product_ids[
                np.lexsort((product_ids, -mean_scores))[:10]
            ].tolist()
    return fixture


def file_sha256(path: Path) -> str:
    """Compute an artifact fingerprint."""
    return hashlib.sha256(path.read_bytes()).hexdigest()


def generate_fixtures(
    root: Path, workload: str, train: int, size: int, candidates: int
) -> None:
    """Write a fresh bundle, independent JSONL answers and run metadata."""
    root.mkdir(parents=True, exist_ok=False)
    rng = np.random.default_rng(42)
    model_bundle = (
        train_ticket_classifiers if workload == "A" else train_product_rankers
    )(train, rng)
    model_path = root / "model.joblib"
    joblib.dump(model_bundle, model_path)
    model_version = file_sha256(model_path)
    rows_path = root / "rows.jsonl"
    reference_ns = 0
    with rows_path.open("w", encoding="utf-8") as rows_file:
        if workload == "A":
            evaluation_inputs = generate_tickets(size, rng)
        else:
            evaluation_inputs = (
                {
                    "user": int(rng.integers(1, 5001)),
                    "items": (
                        rng.choice(10000, candidates, replace=False) + 1
                    ).tolist(),
                }
                for _ in range(size)
            )
        for model_input in evaluation_inputs:
            model_input.pop("labels", None)
            start_ns = perf_counter_ns()
            fixture = build_reference_case(model_bundle, model_input)
            reference_ns += perf_counter_ns() - start_ns
            rows_file.write(
                json.dumps({**fixture, "version": model_version}, separators=(",", ":"))
                + "\n"
            )
    manifest = {
        "workload": workload,
        "train": train,
        "size": size,
        "seed": 42,
        "model_sha256": model_version,
        "rows_sha256": file_sha256(rows_path),
        "direct_ns": reference_ns,
    }
    (root / "manifest.json").write_text(json.dumps(manifest, indent=2) + "\n")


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
    generate_fixtures(**vars(args))
