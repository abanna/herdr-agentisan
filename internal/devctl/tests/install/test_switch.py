"""Run the main switch outcomes directly, without the Go toolchain."""
import subprocess
from pathlib import Path

import pytest


@pytest.mark.parametrize("case", ["install", "start", "used", "late-use"])
def test_switch(tmp_path, case):
    home = tmp_path / "private host"
    home.mkdir()
    driver = Path(__file__).resolve().with_name("check.py")
    result = subprocess.run(
        ["/usr/bin/python3", "-I", driver, home, case],
        cwd=driver.parents[2], capture_output=True, text=True, timeout=90,
        env={
            "HOME": str(home), "PATH": "/usr/bin:/bin", "TMPDIR": str(home),
            "HERDR_SOCKET_PATH": str(home / "h.sock"),
            "HERDR_PLUGIN_STATE_DIR": str(home / "state"),
            "HERDR_PLUGIN_CONFIG_DIR": str(home / "config"),
        },
    )
    assert result.returncode == 0, result.stdout + result.stderr
