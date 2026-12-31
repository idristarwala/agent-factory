# Adversarial domain-pack challenge

This challenge invites outside authors to submit difficult declarative domain packs. Accepted packs run in an isolated evaluation environment and join the generality and false-discovery evaluations.

## Accepted package format

A pack is a folder with:

- `domain.yaml`
- `schema.json`
- `policies.yaml`
- `SKILL.md`
- `LICENSE`
- optional `eval-cases.jsonl` and public `labels/`

Packs must stay declarative. Stdio commands, scripts, and compiled binaries are refused.

## Licensing and attribution

Every pack needs a license file. Published results name the pack, author, license, and intake id.

## Prohibited content

Intake rejects:

- personal data
- secrets, tokens, and credentials
- executable payloads (`.py`, `.sh`, `.exe`, and similar)
- invalid schemas or missing required files
- packs larger than 2 MiB

## Size limits

The uncompressed pack must be at most 2 MiB.

## Labels

Public proposals attach labels in the pack or describe them in the issue. Private holdout labels use the separate route below and are never posted on a public issue.

## Review process

1. Open a public proposal with `.github/ISSUE_TEMPLATE/adversarial-challenge.md`.
2. Maintainers run `agent-factory challenge-intake --path <dir>` or `POST /api/challenges/packs`.
3. Accepted packs are evaluated with `POST /api/challenges/packs/{id}/evaluate` in an isolated environment: secrets stripped, no outbound network credentials, declarative files only.
4. Results are published with attribution. Independent reproduction is invited.

## Private holdout route

Agree on a private channel with the maintainers and send the labels there. Record the pack through the same intake API with `private_holdout: true`. Do not attach those labels to the public issue.

## Example pack

`benchmarks/challenges/example-late-delivery` is a maintainer-created pack that passes intake.

## External findings

If a pack author wants a discovered pattern reviewed, submit it through the existing `POST /api/findings` route. Challenge intake does not create a second finding pipeline.
