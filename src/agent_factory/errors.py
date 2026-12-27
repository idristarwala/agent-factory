"""Visible refusals and operational errors."""

from __future__ import annotations


class FactoryError(Exception):
    """Base error with a reason a person can read."""

    def __init__(self, reason: str) -> None:
        super().__init__(reason)
        self.reason = reason


class Refused(FactoryError):
    """An operation refused or stopped. The reason is always recorded."""


class Conflict(FactoryError):
    """A concurrent actor lost. The winner is kept and the loser is told."""
