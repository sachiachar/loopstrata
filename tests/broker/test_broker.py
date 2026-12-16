"""The test broker's own tests, in Go. They need Go 1.26 or newer, and nothing else; without Go they're skipped."""
import pathlib
import shutil
import subprocess

import pytest

HERE = pathlib.Path(__file__).parent


@pytest.mark.skipif(not shutil.which("go"), reason="Go isn't installed")
@pytest.mark.parametrize("command", [["go", "vet", "./..."], ["go", "test", "-count=1", "./..."]], ids=["vet", "test"])
def test_the_broker(command):
    run = subprocess.run(command, cwd=HERE, capture_output=True, text=True, timeout=600)
    assert run.returncode == 0, run.stdout + run.stderr
