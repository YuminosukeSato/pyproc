"""Deterministic synthetic training sets and a direct-Python inference oracle."""

import argparse
import hashlib
import json
import os
from collections.abc import Iterable
from dataclasses import dataclass
from pathlib import Path
from time import perf_counter_ns
from typing import Any, Final, TextIO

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
CATEGORIES: Final = tuple(
    "billing access shipping export search storage dashboard integration".split()
)
PRIORITIES: Final = ("routine", "urgent", "critical")
_SEED: Final = 42


class TicketWorkload:
    """Generate and classify synthetic support tickets."""

    @staticmethod
    def generate_tickets(ticket_count: int, rng: np.random.Generator) -> list[Data]:
        """Create new tickets with shared numbers across five tenants."""
        text_lengths: Final = rng.permutation(
            np.resize([512] * 14 + [2048] * 5 + [8192], ticket_count)
        )
        return [
            TicketWorkload.__ticket(ticket_index, text_length, rng)
            for ticket_index, text_length in enumerate(text_lengths)
        ]

    @staticmethod
    def __ticket(ticket_index: int, text_length: int, rng: np.random.Generator) -> Data:
        """Draw one ticket from the seeded workload distribution."""
        category: Final = str(rng.choice(CATEGORIES))
        urgency: Final = str(rng.choice(PRIORITIES))
        symptom: Final = rng.choice(
            ["missing", "offline", "disabled", "slow", "delayed"]
        )
        deadline: Final = rng.choice(["today", "tomorrow", "next week"])
        action: Final = rng.choice(["view", "update", "restore", "configure"])
        scope: Final = rng.choice(["branch", "team", "company", "one user"])
        sentence: Final = (
            f"Please {action} my {category} settings by {deadline}. "
            f"The {category} page is {symptom}. Impact for {scope} is {urgency}. "
        )
        return {
            "tenant": ticket_index % 5 + 1,
            "ticket": ticket_index // 5 + 1,
            "text": (sentence * (1 + text_length // len(sentence)))[:text_length],
            "labels": [category, urgency],
        }

    @staticmethod
    def train_ticket_classifiers(training_size: int, rng: np.random.Generator) -> Data:
        """Fit independent category and urgency pipelines."""
        training_tickets: Final = TicketWorkload.generate_tickets(training_size, rng)
        texts: Final = [ticket["text"] for ticket in training_tickets]
        models: Final = [
            make_pipeline(
                TfidfVectorizer(), LogisticRegression(random_state=_SEED)
            ).fit(texts, [ticket["labels"][label_index] for ticket in training_tickets])
            for label_index in range(2)
        ]
        return {"models": models, "workload": "A"}


class ProductWorkload:
    """Train and evaluate rankers on synthetic user and product pairs."""

    @staticmethod
    def join_user_product_features(
        model_bundle: Data, user_indices: np.ndarray, product_indices: np.ndarray
    ) -> np.ndarray:
        """Join 16 user features and 16 product features per candidate."""
        return np.hstack(
            (
                model_bundle["users"][user_indices],
                model_bundle["products"][product_indices],
            )
        )

    @staticmethod
    def train_product_rankers(training_size: int, rng: np.random.Generator) -> Data:
        """Fit two gradient boosters on synthetic user and product pairs."""
        model_bundle: Final[Data] = {
            "users": rng.normal(size=(5000, 16)),
            "products": rng.normal(size=(10000, 16)),
            "models": [],
            "workload": "B",
        }
        pair_features: Final = ProductWorkload.join_user_product_features(
            model_bundle,
            rng.integers(5000, size=training_size),
            rng.integers(10000, size=training_size),
        )
        affinity: Final = (
            np.sum(pair_features[:, :16] * pair_features[:, 16:], axis=1) / 4
        )
        for target_score in (
            affinity + pair_features[:, 1] + pair_features[:, 17],
            affinity + pair_features[:, 6] - pair_features[:, 20],
        ):
            model_bundle["models"].append(
                HistGradientBoostingClassifier(random_state=_SEED, max_iter=40).fit(
                    pair_features, target_score + rng.normal(size=training_size) > 0
                )
            )
        return model_bundle

    @staticmethod
    def top_ten(product_ids: np.ndarray, predictions: list[Data]) -> list[int]:
        """Rank by average score, breaking ties by ascending product ID."""
        mean_scores: Final = np.mean(
            [prediction["scores"] for prediction in predictions], axis=0
        )
        return product_ids[np.lexsort((product_ids, -mean_scores))[:10]].tolist()


generate_tickets: Final = TicketWorkload.generate_tickets
train_ticket_classifiers: Final = TicketWorkload.train_ticket_classifiers
join_user_product_features: Final = ProductWorkload.join_user_product_features
train_product_rankers: Final = ProductWorkload.train_product_rankers


def score_model(model_bundle: Data, model_index: int, model_input: Data) -> Data:
    """Run one requested model for a ticket or the full candidate batch."""
    model: Final = model_bundle["models"][model_index]
    if model_bundle["workload"] == "A":
        class_probabilities: Final = model.predict_proba([model_input["text"]])[0]
        return {
            "label": str(model.classes_[class_probabilities.argmax()]),
            "scores": class_probabilities.tolist(),
        }
    product_indices: Final = np.asarray(model_input["items"]) - 1
    user_indices: Final = np.full(product_indices.size, model_input["user"] - 1)
    product_scores: Final = model.predict_proba(
        join_user_product_features(model_bundle, user_indices, product_indices)
    )[:, 1]
    return {"scores": product_scores.tolist()}


def build_reference_case(model_bundle: Data, model_input: Data) -> Data:
    """Compute expected model outputs and both top tens outside the API."""
    predictions: Final = [
        score_model(model_bundle, model_index, model_input) for model_index in range(2)
    ]
    fixture: Final[Data] = {"input": model_input, "expected": predictions}
    if model_bundle["workload"] == "B":
        product_ids: Final = np.array(model_input["items"])
        for model_count in (1, 2):
            fixture[f"top{model_count}"] = ProductWorkload.top_ten(
                product_ids, predictions[:model_count]
            )
    return fixture


def file_sha256(path: Path) -> str:
    """Compute an artifact fingerprint."""
    return hashlib.sha256(path.read_bytes()).hexdigest()


@dataclass(frozen=True)
class FixtureGenerator:
    """Keep one workload's output path, training size and sample sizes fixed."""

    root: Final[Path]
    workload: Final[str]
    train: Final[int]
    size: Final[int]
    candidates: Final[int]

    def __inputs(self, rng: np.random.Generator) -> Iterable[Data]:
        """Generate evaluation inputs without passing training labels to the worker."""
        if self.workload == "A":
            return (
                {key: value for key, value in ticket.items() if key != "labels"}
                for ticket in generate_tickets(self.size, rng)
            )
        return (
            {
                "user": int(rng.integers(1, 5001)),
                "items": (
                    rng.choice(10000, self.candidates, replace=False) + 1
                ).tolist(),
            }
            for _ in range(self.size)
        )

    @staticmethod
    def __write_case(
        rows_file: TextIO, model_bundle: Data, model_input: Data, model_version: str
    ) -> int:
        """Write one fixture and report scoring time excluding serialization."""
        start_ns: Final = perf_counter_ns()
        fixture: Final = build_reference_case(model_bundle, model_input)
        elapsed_ns: Final = perf_counter_ns() - start_ns
        rows_file.write(
            json.dumps({**fixture, "version": model_version}, separators=(",", ":"))
            + "\n"
        )
        return elapsed_ns

    def generate(self) -> None:
        """Train once and persist the model, reference answers and run metadata."""
        self.root.mkdir(parents=True, exist_ok=False)
        rng: Final = np.random.default_rng(_SEED)
        trainer: Final = (
            train_ticket_classifiers if self.workload == "A" else train_product_rankers
        )
        model_bundle: Final = trainer(self.train, rng)
        model_path: Final = self.root / "model.joblib"
        joblib.dump(model_bundle, model_path)
        model_version: Final = file_sha256(model_path)
        rows_path: Final = self.root / "rows.jsonl"
        with rows_path.open("w", encoding="utf-8") as rows_file:
            reference_ns: Final = sum(
                self.__write_case(rows_file, model_bundle, model_input, model_version)
                for model_input in self.__inputs(rng)
            )
        manifest: Final = {
            "workload": self.workload,
            "train": self.train,
            "size": self.size,
            "seed": _SEED,
            "model_sha256": model_version,
            "rows_sha256": file_sha256(rows_path),
            "direct_ns": reference_ns,
        }
        (self.root / "manifest.json").write_text(json.dumps(manifest, indent=2) + "\n")


def generate_fixtures(
    root: Path, workload: str, train: int, size: int, candidates: int
) -> None:
    """Write a fresh bundle, independent JSONL answers and run metadata."""
    FixtureGenerator(root, workload, train, size, candidates).generate()


def main() -> None:
    """Generate fixtures for the selected workload."""
    parser: Final = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("workload", choices=["A", "B"])
    parser.add_argument("root", type=Path)
    parser.add_argument("--train", type=int, default=50000)
    parser.add_argument("--size", type=int, default=10000)
    parser.add_argument("--candidates", type=int, choices=[10, 50, 200], default=50)
    args: Final = parser.parse_args()
    if args.train < 100 or args.size < 1:
        parser.error("require at least 100 training and one evaluation example")
    generate_fixtures(args.root, args.workload, args.train, args.size, args.candidates)


if __name__ == "__main__":
    main()
