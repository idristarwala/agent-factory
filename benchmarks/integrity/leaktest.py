"""Shared leak test for benchmark fixtures.

It answers one question: can the answer be recovered from what the agent sees,
without solving the task? It looks for label columns, label values, and planted
markers in the input, and it runs trivial baselines that should not do well.

`fixtures.py` lists the fixtures it runs on. The checklist that explains each
rule is `.agents/skills/benchmark-integrity/SKILL.md`.
"""

from __future__ import annotations

import csv
import json
import re
from collections import Counter, defaultdict
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any, Callable, Iterable

# Share of the majority guess's errors that a trivial baseline may remove.
# Measuring errors removed, not accuracy, keeps rare labels from hiding a leak:
# always answering "no" is 95% accurate when 5% of rows are positive.
CONTENT_LIMIT = 0.90
# An id, a row's position, or the number of rows that share a value says nothing
# about the task, so those baselines get much less room.
STRUCTURE_LIMIT = 0.50
# How well an id or a position may rank rare rows first or last (0.5 is chance).
ORDER_LIMIT = 0.90
# Ranking fewer rows than this happens by luck.
MIN_RANKED = 5
# A numeric answer copied into the input gives an error below this.
NUMERIC_LIMIT = 0.02

# Words that describe a planted case. They never belong in agent input.
MARKERS = (
    "planted",
    "ground_truth",
    "null_control",
    "near_miss",
    "oracle",
    "holdout_label",
    "injected",
    "answer_key",
)

# Answer columns that hold the id of another row.
LINKS = ("duplicate_of",)

# Label values too common to mean anything when they appear in the input.
PLAIN_VALUES = {"", "none", "true", "false", "null", "yes", "no", "other", "unknown"}


def read_jsonl(path: Path) -> list[dict[str, Any]]:
    lines = Path(path).read_text(encoding="utf-8").splitlines()
    return [json.loads(line) for line in lines if line.strip()]


def normal(value: Any) -> str:
    """Lower-case words separated by one space, so `late_delivery` equals `Late delivery`."""
    return " ".join(re.findall(r"[^\W_]+", str(value).lower()))


def contains_phrase(text: str, phrase: str) -> bool:
    return bool(phrase) and f" {phrase} " in f" {text} "


def flat_values(value: Any) -> Iterable[Any]:
    if isinstance(value, dict):
        for item in value.values():
            yield from flat_values(item)
    elif isinstance(value, (list, tuple)):
        for item in value:
            yield from flat_values(item)
    else:
        yield value


def telling_values(values: Iterable[Any]) -> set[str]:
    """Label values that would give an answer away if the input contained them."""
    found = set()
    for value in flat_values(list(values)):
        text = normal(value)
        if text in PLAIN_VALUES or len(text) < 3 or not re.search(r"[a-z]", text):
            continue
        found.add(text)
    return found


def is_number(value: Any) -> bool:
    if isinstance(value, bool) or value is None:
        return False
    try:
        float(value)
    except (TypeError, ValueError):
        return False
    return True


def shape(value: Any) -> str:
    """The format of an id: letters become A, digits become 9."""
    return re.sub(r"[0-9]", "9", re.sub(r"[^\W\d_]", "A", str(value)))


@dataclass
class Fixture:
    """Agent rows and their labels, joined by id, in the order the agent gets them."""

    name: str
    train_agent: list[dict[str, Any]]
    train_labels: list[dict[str, Any]]
    heldout_agent: list[dict[str, Any]]
    heldout_labels: list[dict[str, Any]]
    # Label columns that hold an answer. Each one is a target for the baselines.
    answers: tuple[str, ...]
    # Columns that may be in both files because they are not answers.
    shared: tuple[str, ...] = ("id",)
    # Extra planted-case words for this fixture, such as scenario names.
    markers: tuple[str, ...] = ()
    # Set when the agent never sees the id.
    id_hidden: bool = False
    # Answer column -> why its value is expected in the input, as in an extraction task.
    value_in_input: dict[str, str] = field(default_factory=dict)
    # Label value -> why this phrase is ordinary wording here and not a leak.
    plain_words: dict[str, str] = field(default_factory=dict)
    # (feature, answer column) -> why this baseline is expected to do well.
    easy: dict[tuple[str, str], str] = field(default_factory=dict)


def check_names_and_values(fx: Fixture) -> list[str]:
    problems: list[str] = []
    label_columns = {key for row in fx.train_labels + fx.heldout_labels for key in row} - set(fx.shared)
    markers = {normal(m) for m in MARKERS + tuple(fx.markers)}
    searched = [a for a in fx.answers if a not in fx.value_in_input and a not in LINKS]
    plain = {normal(word) for word in fx.plain_words}
    used: set[str] = set()
    links = {str(row.get("id")): {normal(row[a]) for a in LINKS if row.get(a)} for row in fx.train_labels + fx.heldout_labels}
    answers = telling_values(row.get(a) for row in fx.train_labels + fx.heldout_labels for a in searched)
    seen: set[str] = set()
    for row in fx.train_agent + fx.heldout_agent:
        for key, value in row.items():
            if key == "id" and fx.id_hidden:
                continue
            if key in label_columns:
                seen.add(f"label column {key} is in the agent input")
            texts = [normal(key)] + [normal(v) for v in flat_values(value)]
            for text in texts:
                for marker in markers:
                    if contains_phrase(text, marker):
                        seen.add(f"{key} contains the planted-case marker {marker!r}")
                for answer in answers:
                    if contains_phrase(text, answer):
                        used.add(answer)
                        if answer not in plain:
                            seen.add(f"{key} contains the label value {answer!r}")
                for other in links.get(str(row.get("id")), ()):
                    if contains_phrase(text, other):
                        seen.add(f"{key} names the row that this row repeats")
    problems.extend(sorted(seen))
    for word in sorted(plain - used):
        problems.append(f"the exception for {word!r} is no longer needed, remove it")
    return problems


def check_ids(fx: Fixture) -> list[str]:
    problems: list[str] = []
    splits = {"train": (fx.train_agent, fx.train_labels), "heldout": (fx.heldout_agent, fx.heldout_labels)}
    for split, (agent, labels) in splits.items():
        agent_ids = [str(row.get("id")) for row in agent]
        label_ids = [str(row.get("id")) for row in labels]
        if len(set(agent_ids)) != len(agent_ids):
            problems.append(f"{split} has repeated agent ids")
        if set(agent_ids) != set(label_ids):
            problems.append(f"{split} agent ids and label ids differ")
    both = {str(r.get("id")) for r in fx.train_agent} & {str(r.get("id")) for r in fx.heldout_agent}
    if both:
        problems.append(f"{len(both)} ids are in both train and heldout, such as {sorted(both)[0]}")
    return problems


def template(row: dict[str, Any], column: str) -> str:
    """A text with the row's other values and its numbers removed."""
    text = normal(row.get(column))
    others = [normal(v) for k, v in row.items() if k != column for v in flat_values(v)]
    for other in sorted(filter(None, others), key=len, reverse=True):
        text = f" {text} ".replace(f" {other} ", " ").strip()
    return " ".join(re.sub(r"\d+", "9", text).split())


def features(rows: list[dict[str, Any]], id_hidden: bool) -> tuple[dict[str, list[Any]], set[str]]:
    """Trivial features of each row, and the names of those that are only structure."""
    columns = sorted({key for row in rows for key in row} - {"id"})
    out: dict[str, list[Any]] = {}
    structure: set[str] = set()
    for column in columns:
        values = [row.get(column) for row in rows]
        keys = [json.dumps(v, sort_keys=True) if isinstance(v, (dict, list)) else str(v) for v in values]
        if all(is_number(v) or v in (None, "") for v in values):
            out[f"value of {column}"] = [float(v) if is_number(v) else None for v in values]
        else:
            out[f"value of {column}"] = keys
            out[f"wording of {column}"] = [template(row, column) for row in rows]
        counts = Counter(keys)
        out[f"rows sharing {column}"] = [float(counts[key]) for key in keys]
        structure.add(f"rows sharing {column}")
    if not id_hidden:
        ids = [str(row.get("id")) for row in rows]
        out["format of id"] = [shape(i) for i in ids]
        out["last character of id"] = [i[-1:] for i in ids]
        structure |= {"format of id", "last character of id"}
    return out, structure


def fit_lookup(xs: list[Any], ys: list[str], default: str) -> Callable[[Any], str]:
    table: dict[Any, Counter] = defaultdict(Counter)
    for x, y in zip(xs, ys):
        table[x][y] += 1
    best = {x: counts.most_common(1)[0][0] for x, counts in table.items()}
    return lambda x: best.get(x, default)


def fit_cut(xs: list[Any], ys: list[str], default: str) -> Callable[[Any], str]:
    """Best single cut on a number, with one answer on each side."""
    pairs = sorted((x, y) for x, y in zip(xs, ys) if x is not None)
    right = Counter(y for _, y in pairs)
    left: Counter = Counter()
    best = (max(right.values(), default=0), float("-inf"), default, default)
    for index, (x, y) in enumerate(pairs[:-1]):
        left[y] += 1
        right[y] -= 1
        following = pairs[index + 1][0]
        if following == x:
            continue
        low, low_hits = left.most_common(1)[0]
        high, high_hits = right.most_common(1)[0]
        if low_hits + high_hits > best[0]:
            best = (low_hits + high_hits, (x + following) / 2, low, high)
    _, cut, low, high = best
    return lambda x: default if x is None else (low if x <= cut else high)


def errors_removed(predicted: list[str], actual: list[str], majority: str) -> float:
    """1.0 is perfect, 0.0 is no better than always giving the commonest train answer."""
    misses = sum(1 for p, a in zip(predicted, actual) if p != a)
    base = sum(1 for a in actual if a != majority)
    return 1.0 - misses / base if base else 0.0


def by_id(labels: list[dict[str, Any]]) -> dict[str, dict[str, Any]]:
    return {str(row.get("id")): row for row in labels}


def targets(fx: Fixture) -> dict[str, Callable[[dict[str, Any]], str]]:
    """What the baselines try to predict. Links between rows become linked or not."""
    out: dict[str, Callable[[dict[str, Any]], str]] = {}
    for name in fx.answers:
        if name in LINKS:
            out[name] = lambda row, name=name: str(bool(row.get(name)))
        else:
            out[name] = lambda row, name=name: json.dumps(row.get(name), sort_keys=True)
    return out


def baseline_scores(fx: Fixture) -> dict[tuple[str, str], tuple[float, float]]:
    """(feature, answer) -> (errors removed on heldout, limit). Fitted on train only."""
    train_x, structure = features(fx.train_agent, fx.id_hidden)
    held_x, _ = features(fx.heldout_agent, fx.id_hidden)
    train_by, held_by = by_id(fx.train_labels), by_id(fx.heldout_labels)
    scores: dict[tuple[str, str], tuple[float, float]] = {}
    for answer, read in targets(fx).items():
        train_y = [read(train_by[str(row["id"])]) for row in fx.train_agent]
        held_y = [read(held_by[str(row["id"])]) for row in fx.heldout_agent]
        majority = Counter(train_y).most_common(1)[0][0]
        for name in sorted(set(train_x) & set(held_x)):
            fits = [fit_lookup]
            if all(x is None or isinstance(x, float) for x in train_x[name] + held_x[name]):
                fits.append(fit_cut)
            best = max(
                errors_removed([fit(train_x[name], train_y, majority)(x) for x in held_x[name]], held_y, majority)
                for fit in fits
            )
            scores[(name, answer)] = (best, STRUCTURE_LIMIT if name in structure else CONTENT_LIMIT)
    return scores


def rank_score(order: list[Any], positive: list[bool]) -> float:
    """Chance that a positive row comes after a negative one. Ties count half."""
    after = total = 0.0
    for x, x_positive in zip(order, positive):
        if not x_positive:
            continue
        for y, y_positive in zip(order, positive):
            if y_positive:
                continue
            total += 1
            after += 1.0 if x > y else 0.5 if x == y else 0.0
    return after / total if total else 0.5


def check_order(fx: Fixture) -> list[str]:
    """Planted rows must not be the last rows of the file or have the highest ids."""
    problems = []
    for split, agent, labels in (
        ("train", fx.train_agent, by_id(fx.train_labels)),
        ("heldout", fx.heldout_agent, by_id(fx.heldout_labels)),
    ):
        orders: dict[str, list[Any]] = {"row position": list(range(len(agent)))}
        if not fx.id_hidden:
            # Longer ids sort after shorter ones, so EX-1000 comes after EX-999.
            orders["id order"] = [(len(str(r["id"])), str(r["id"])) for r in agent]
        for answer, read in targets(fx).items():
            ys = [read(labels[str(row["id"])]) for row in agent]
            for value, count in sorted(Counter(ys).items()):
                if count < MIN_RANKED or len(ys) - count < MIN_RANKED:
                    continue
                for name, order in orders.items():
                    score = rank_score(order, [y == value for y in ys])
                    if max(score, 1 - score) >= ORDER_LIMIT and (name, answer) not in fx.easy:
                        problems.append(f"{split}: {name} separates {answer}={value} from the other rows ({score:.2f})")
    return problems


def check_numeric_copies(fx: Fixture) -> list[str]:
    """A numeric answer must not be one of the input columns."""
    problems = []
    labels = by_id(fx.train_labels + fx.heldout_labels)
    rows = fx.train_agent + fx.heldout_agent
    for answer in fx.answers:
        actual = [labels[str(row["id"])].get(answer) for row in rows]
        if not all(is_number(a) for a in actual) or len({float(a) for a in actual}) < 3:
            continue
        size = sum(abs(float(a)) for a in actual)
        for column in sorted({key for row in rows for key in row} - {"id"}):
            series = [list(flat_values(row.get(column))) for row in rows]
            for position in {0, -1}:
                guess = [float(s[position]) if s and is_number(s[position]) else None for s in series]
                if None in guess:
                    continue
                error = sum(abs(g - float(a)) for g, a in zip(guess, actual)) / size
                if error <= NUMERIC_LIMIT:
                    problems.append(f"{column} repeats the numeric answer {answer} (WAPE {error:.3f})")
    return sorted(set(problems))


def check_fixture(fx: Fixture) -> list[str]:
    """Every way this fixture gives its answers away. Empty means none was found."""
    if not fx.train_agent or not fx.heldout_agent:
        return [f"{fx.name}: a split has no agent rows, so nothing was checked"]
    problems = check_ids(fx)
    if problems:  # the baselines join on ids
        return [f"{fx.name}: {p}" for p in problems]
    problems += check_names_and_values(fx)
    problems += check_order(fx)
    problems += check_numeric_copies(fx)
    scores = baseline_scores(fx)
    for key, (score, limit) in sorted(scores.items()):
        if score >= limit and key not in fx.easy:
            problems.append(f"{key[0]} alone predicts {key[1]}: it removes {score:.0%} of the majority guess's errors")
    for key in sorted(fx.easy):
        score, limit = scores.get(key, (0.0, 1.0))
        if key in scores and score < limit:
            problems.append(f"the exception for {key[0]} -> {key[1]} is no longer needed, remove it")
        elif key not in scores and key[0] not in ("row position", "id order"):
            problems.append(f"the exception for {key[0]} -> {key[1]} names no baseline")
    for column in sorted(set(fx.value_in_input) - set(fx.answers)):
        problems.append(f"value_in_input names {column}, which is not an answer")
    return [f"{fx.name}: {p}" for p in problems]


def truth_words(truth: dict[str, Any]) -> set[str]:
    """Pattern ids, mechanisms, and scenario names from a ground-truth file."""
    words: set[Any] = {truth.get("scenario_id")}
    for item in list(truth.get("patterns") or []) + list(truth.get("oracle_predictions") or []):
        words |= {item.get("mechanism"), item.get("effect")}
    words |= set((truth.get("pattern_vocab") or {}).get("mechanisms") or [])
    return telling_values(word for word in words if word)


def check_tables(name: str, folders: list[Path], truth: dict[str, Any], allowed: dict[str, str] | None = None) -> list[str]:
    """Check CSV tables whose answers are patterns, as in Phase 13.

    `allowed` maps a phrase to the reason it is an ordinary value in these tables.
    """
    allowed = {normal(k): v for k, v in (allowed or {}).items()}
    words = truth_words(truth) | {normal(m) for m in MARKERS}
    pattern_ids = {str(p.get("id")) for p in truth.get("patterns") or [] if p.get("id")}
    found: set[str] = set()
    used: set[str] = set()
    tables = 0
    for folder in folders:
        for path in sorted(Path(folder).rglob("*.csv")):
            tables += 1
            where = f"{Path(folder).name}/{path.name}"
            with path.open(encoding="utf-8", newline="") as handle:
                reader = csv.DictReader(handle)
                rows = list(reader)
                columns = reader.fieldnames or []
            for column in columns:
                for text in {normal(column)} | {normal(row.get(column)) for row in rows}:
                    for word in words:
                        if contains_phrase(text, word):
                            used.add(word)
                            if word not in allowed:
                                found.add(f"{where} column {column} contains {word!r}")
                if pattern_ids & {str(row.get(column)) for row in rows}:
                    found.add(f"{where} column {column} contains a pattern id")
    if not tables:
        found.add("no agent tables were found, so nothing was checked")
    for word in sorted(set(allowed) - used):
        found.add(f"the exception for {word!r} is no longer needed, remove it")
    return [f"{name}: {p}" for p in sorted(found)]
