.PHONY: venv test lint format typecheck quickstart evaluate package check

PYTHON ?= python3
VENV := .venv
BIN := $(VENV)/bin

venv: $(BIN)/python

$(BIN)/python:
	$(PYTHON) -m venv $(VENV)
	$(BIN)/pip install -e ".[dev]"

test: venv
	$(BIN)/pytest

lint: venv
	$(BIN)/ruff check src tests

format: venv
	$(BIN)/ruff format --check src tests

typecheck: venv
	$(BIN)/mypy src/agent_factory

quickstart: venv
	$(BIN)/python -m agent_factory.quickstart

evaluate: venv
	$(BIN)/python -m agent_factory.eval.generate
	$(BIN)/python -m agent_factory.eval.experiment
	$(BIN)/python -m agent_factory.eval.planted

package: venv
	$(BIN)/pip install build
	$(BIN)/python -m build

check: test lint format typecheck
