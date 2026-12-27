from agent_factory.quickstart import run


def test_quickstart_runs_without_a_key(tmp_path):
    result = run(tmp_path / "quickstart.db")
    assert result["later_answer"] == "split"
    assert result["within_fifteen_minutes"] is True
    assert result["explanation_has_configuration"] is True
