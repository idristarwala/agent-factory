# Support routing provenance

- Source: Banking77, PolyAI task-specific datasets.
- URL: https://github.com/PolyAI-LDN/task-specific-datasets/tree/master/banking_data
- License: Creative Commons Attribution 4.0 International (CC BY 4.0)
- Sample: eight intents (`card_arrival`, `card_linking`, `exchange_rate`, `activate_my_card`, `lost_or_stolen_card`, `pin_blocked`, `transfer_timing`, `beneficiary_not_allowed`). 36 train, 24 held-out. Every intent appears in training.
- Rebuild: `python3 benchmarks/live-domain-proof/prepare.py`
