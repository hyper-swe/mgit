"""Exercise frozen-source worktree creation with an explicitly supplied mgit binary."""
import json
from pathlib import Path
import sqlite3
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


    def args(task, where):
        return [binary, "worktree", "add", str(where), "--task-id", task,
                "--git-commit", commit, "--json"]

    # Interrupt final registration after the directory and ref exist. A new
    # CLI process must use the durable reservation, not the previous process.
    db = sqlite3.connect(repo / ".mgit" / "index.db", isolation_level=None)
    try:
        for suffix in ("intact", "edited", "replaced"):
            task = "recover-" + suffix
            where = root / task
            db.execute("CREATE TRIGGER interrupt_binding BEFORE INSERT ON worktrees "
                       "BEGIN SELECT RAISE(ABORT, 'fixture interruption'); END")
            try:
                stopped = subprocess.run(args(task, where), cwd=repo, capture_output=True)
                assert stopped.returncode and b"fixture interruption" in stopped.stderr, stopped
                assert not stopped.stdout
            finally:
                db.execute("DROP TRIGGER interrupt_binding")
            assert db.execute("SELECT count(*) FROM worktrees WHERE task_id=?", (task,)).fetchone() == (0,)
            assert db.execute("SELECT count(*) FROM worktree_reservations WHERE task_id=?", (task,)).fetchone() == (1,)
            if suffix == "edited":
                (where / "tracked").write_bytes(b"keep the edit")
            elif suffix == "replaced":
                where.rename(root / "displaced")
                where.mkdir()
            identity = where.stat()
            retry = subprocess.run(args(task, where), cwd=repo, capture_output=True)
            assert where.stat().st_ino == identity.st_ino
            if suffix == "intact":
                assert retry.returncode == 0, retry.stderr
                result = json.loads(retry.stdout)
                assert (result["source_git_commit"], result["source_git_tree"]) == (commit, tree)
                assert db.execute("SELECT count(*) FROM worktree_reservations WHERE task_id=?", (task,)).fetchone() == (0,)
                assert db.execute("SELECT source_git_commit,source_git_tree FROM worktrees WHERE task_id=?", (task,)).fetchone() == (commit, tree)
            else:
                assert retry.returncode and b"recovery required" in retry.stderr, retry
                assert not retry.stdout
                assert db.execute("SELECT count(*) FROM worktrees WHERE task_id=?", (task,)).fetchone() == (0,)
                assert db.execute("SELECT count(*) FROM worktree_reservations WHERE task_id=?", (task,)).fetchone() == (1,)
                if suffix == "edited":
                    assert (where / "tracked").read_bytes() == b"keep the edit"
                else:
                    assert list(where.iterdir()) == []
        # Two independent processes compete for one task or one destination.
        for same_task in (True, False):
            tasks = ["race-task", "race-task"] if same_task else ["race-left", "race-right"]
            paths = [root / "one", root / "two"] if same_task else [root / "shared"] * 2
            ps = [subprocess.Popen(args(t, p), cwd=repo, stdout=subprocess.PIPE,
                                   stderr=subprocess.PIPE) for t, p in zip(tasks, paths)]
            outputs = [p.communicate(timeout=60) for p in ps]
            winners = [i for i, p in enumerate(ps) if p.returncode == 0]
            assert len(winners) == 1, outputs
            i = winners[0]
            assert json.loads(outputs[i][0])["task_id"] == tasks[i]
            assert not outputs[1-i][0]
            assert db.execute("SELECT path,source_git_commit FROM worktrees WHERE task_id IN (?,?)", tasks).fetchall() == [(str(paths[i]), commit)]
            assert (paths[i] / "tracked").read_bytes() == b"A\n"
            if same_task:
                assert not paths[1-i].exists()
        assert source_state() == before
    finally:
        db.close()


if __name__ == "__main__":
    with tempfile.TemporaryDirectory() as temp:
        scenario(Path(temp), str(Path(sys.argv[1]).resolve()))
