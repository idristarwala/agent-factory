.PHONY: venv test lint typecheck check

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

typecheck: venv
	$(BIN)/mypy src/agent_factory

check: test lint typecheck
