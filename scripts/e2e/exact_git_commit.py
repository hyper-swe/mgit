"""Exercise frozen-source worktree creation with an explicitly supplied mgit binary."""
import json
from pathlib import Path
import subprocess
import sys
import tempfile


def scenario(root, binary):
    repo = root / "source"
    repo.mkdir()

    def run(*args):
        return subprocess.check_output(args, cwd=repo)

    def git(*args):
        return run("git", "-c", "user.name=Fixture", "-c",
                   "user.email=fixture@example.invalid", *args)

    git("init", "-q")
    tracked = repo / "tracked"
    tracked.write_bytes(b"A\n")
    (repo / ".gitignore").write_bytes(b".mgit/\n")
    git("add", ".")
    git("commit", "-qm", "A")
    commit = git("rev-parse", "HEAD").decode().strip()
    tree = git("rev-parse", "HEAD^{tree}").decode().strip()
    run(binary, "init")
    tracked.write_bytes(b"B\n")
    git("commit", "-qam", "B")
    tracked.write_bytes(b"staged\n")
    git("add", "tracked")
    tracked.write_bytes(b"unstaged\n")
    (repo / "extra").write_bytes(b"untracked\n")

    def source_state():
        return (git("rev-parse", "HEAD"), git("ls-files", "--stage"),
                tracked.read_bytes(), (repo / "extra").read_bytes())

    before = source_state()
    dest = root / "task"
    receipt = json.loads(run(binary, "worktree", "add", str(dest), "--task-id",
                             "frozen-source", "--git-commit", commit, "--json"))
    assert receipt["source_git_commit"] == commit
    assert receipt["source_git_tree"] == tree
    assert receipt["fork_base"] and receipt["fork_base"] != commit
    assert (dest / "tracked").read_bytes() == b"A\n"
    assert not (dest / "extra").exists()
    assert source_state() == before


if __name__ == "__main__":
    with tempfile.TemporaryDirectory() as temp:
        scenario(Path(temp), str(Path(sys.argv[1]).resolve()))
