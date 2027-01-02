"""What .github/allowed-files.sh refuses: files that run, or instruct an agent, when someone opens the folder."""
import subprocess
from pathlib import Path

import pytest

ROOT = Path(__file__).resolve().parents[2]
SCRIPT = ROOT / ".github/allowed-files.sh"


def run(folder):
    return subprocess.run(["bash", str(SCRIPT)], cwd=folder, capture_output=True, text=True)


def check(folder, path, mode="100644"):
    """Put one path in an empty repository's index, and check it."""
    def git(*args, **options):
        return subprocess.run(["git", *args], cwd=folder, check=True, capture_output=True, text=True, **options).stdout
    git("init", "-q")
    blob = git("hash-object", "-w", "--stdin", input="x").strip()
    git("update-index", "--add", "--cacheinfo", f"{mode},{blob},{path}")
    return run(folder)


def test_this_repository_passes():
    result = run(ROOT)
    assert result.returncode == 0, result.stdout


@pytest.mark.parametrize("path", [
    ".claude/settings.json", ".claude/settings.local.json", ".claude/hooks/start.sh", ".claude/agents/a.md",
    ".claude/commands/a.md", ".claude/skills/add-driver/setup.js", ".claude/skills/a/b/SKILL.md", ".Claude/settings.json",
    ".gemini/settings.json", ".cursor/rules/setup.mdc", ".cursorrules", ".windsurfrules", ".aider.conf.yml", ".mcp.json",
    ".vscode/tasks.json", ".idea/workspace.xml", ".devcontainer/devcontainer.json", ".envrc", ".husky/pre-commit",
    ".github/setup.js", ".github/copilot-instructions.md", ".github/workflows/deploy.yaml", ".github/actions/a/action.yml",
    ".github/CODEOWNERS/x", ".github/ISSUE_TEMPLATE/other.md", ".github/ISSUE_TEMPLATE/decision.md/x", ".github/ISSUE_TEMPLATE/work.md/x", ".github/ISSUE_TEMPLATE/config.yaml",
    "examples/.claude/settings.json", "src/console/.vscode/tasks.json", "opencode.json", "docs/opencode.jsonc",
    ".gitignore/x", 'a"b', "docs/a\tb",
])
def test_refused(tmp_path, path):
    result = check(tmp_path, path)
    assert result.returncode == 1 and "Refused" in result.stdout, result


@pytest.mark.parametrize("mode", ["120000", "160000"])
def test_links_and_submodules_are_refused(tmp_path, mode):
    assert check(tmp_path, "docs/more", mode).returncode == 1


@pytest.mark.parametrize("path", [
    "README.md", "src/schema/model.py", "docs/a..b.md", "docs/résumé.md", ".gitignore",
    ".claude/skills/driver-new/SKILL.md", ".github/workflows/checks.yaml", ".github/workflows/images.yaml",
    ".github/workflows/vulnerabilities.yaml", ".github/workflows/codeql.yaml", ".github/workflows/fuzz.yaml",
    ".github/CODEOWNERS", ".github/ISSUE_TEMPLATE/config.yml", ".github/ISSUE_TEMPLATE/decision.md", ".github/ISSUE_TEMPLATE/problem.md",
    ".github/ISSUE_TEMPLATE/work.md",
])
def test_allowed(tmp_path, path):
    result = check(tmp_path, path)
    assert result.returncode == 0, result.stdout
