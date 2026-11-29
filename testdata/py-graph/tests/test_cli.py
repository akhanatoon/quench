import app.cli

def test_cli():
    assert app.cli.main() == 42
