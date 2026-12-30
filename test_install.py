"""Installer consent is interactive, even with a complete worker report."""
import subprocess
from pathlib import Path


def test_piped_yes_cannot_authorize_install(tmp_path):
    installer = Path(__file__).resolve().with_name("install.py")
    result = subprocess.run(
        [installer, "v1.2.3", "b" * 40, "yes", "passed", "quiet"],
        input="yes\n", text=True, capture_output=True, timeout=10,
        cwd=tmp_path, env={"HOME": str(tmp_path), "PATH": str(tmp_path)},
    )
    assert result.returncode != 0
    assert "Usage:" in result.stderr
    assert not list(tmp_path.iterdir())
