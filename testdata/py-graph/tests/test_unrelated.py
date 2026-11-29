import json

def test_json():
    assert json.loads("42") == 42
