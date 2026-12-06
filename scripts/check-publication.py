#!/usr/bin/env python3
"""Check only the tree/history intended for publication; never print matches."""
import argparse
import json
from pathlib import Path
import re
import subprocess
import sys

RULES = {
    "personal_windows_home": re.compile(r"(?i)[a-z]:[/\\]+Users[/\\]+[A-Za-z0-9_.-]+"),
    "personal_posix_home": re.compile(r"/home/[A-Za-z0-9_.-]+/"),
    "private_key": re.compile(r"-----BEGIN (?:[A-Z]+ )?PRIVATE KEY-----"),
    "service_token": re.compile(r"\b(?:github_pat_[A-Za-z0-9_]{20,}|gh[pousr]_[A-Za-z0-9]{20,}|sk-proj-[A-Za-z0-9_-]{20,})\b"),
}
PRIVATE_FILES = {"secrets.json", "oauth-state.json", "audit.json", "config.json", "ngrok.yml", "frpc.toml"}


def git(repo, *args):
    return subprocess.check_output(["git", "-C", str(repo), *args])


def inspect(path, data, findings, commit=None):
    base = Path(path).name
    if base in PRIVATE_FILES or (base.startswith(".env") and base != ".env.example") or Path(path).suffix.lower() in {".key", ".pem", ".pfx", ".p12", ".log"}:
        findings.append({"path": path, "category": "runtime_or_credential_file", "commit": commit})
    if b"\x00" in data:
        return
    for number, line in enumerate(data.decode("utf-8", errors="replace").splitlines(), 1):
        for category, pattern in RULES.items():
            if pattern.search(line):
                findings.append({"path": path, "line": number, "category": category, "commit": commit})


def check(repo, ref, worktree=False):
    findings = []
    if worktree:
        paths = git(repo, "ls-files", "--cached", "--others", "--exclude-standard", "-z").decode().split("\x00")
        for path in filter(None, paths):
            file = repo / path
            if file.is_file():
                inspect(path, file.read_bytes(), findings)
        return {"files_checked": len(list(filter(None, paths))), "findings": findings}
    revision = git(repo, "rev-parse", "--verify", ref + "^{commit}").decode().strip()
    commits = git(repo, "rev-list", revision).decode().splitlines()
    for commit in commits:
        identity = git(repo, "show", "-s", "--format=%ae%x00%ce", commit).decode().strip().split("\x00")
        if any(email != "noreply@github.com" and not email.endswith("@users.noreply.github.com") for email in identity):
            findings.append({"commit": commit, "category": "non_public_commit_identity"})
        inspect("[commit message]", git(repo, "show", "-s", "--format=%B", commit), findings, commit)
    objects = {}
    for entry in git(repo, "rev-list", "--objects", revision).decode().splitlines():
        oid, _, path = entry.partition(" ")
        objects.setdefault(oid, path)
    process = subprocess.Popen(["git", "-C", str(repo), "cat-file", "--batch"], stdin=subprocess.PIPE, stdout=subprocess.PIPE)
    blobs = 0
    try:
        for oid, path in objects.items():
            process.stdin.write((oid + "\n").encode())
            process.stdin.flush()
            header = process.stdout.readline().decode().strip().split()
            payload = process.stdout.read(int(header[2]))
            process.stdout.read(1)
            if header[1] == "blob":
                blobs += 1
                inspect(path, payload, findings)
    finally:
        process.stdin.close()
        process.wait()
        process.stdout.close()
    return {"commits_checked": len(commits), "blobs_checked": blobs, "findings": findings}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--repo", type=Path, default=Path.cwd())
    parser.add_argument("--ref", default="HEAD")
    parser.add_argument("--worktree", action="store_true", help="inspect tracked and unignored files without commit metadata")
    args = parser.parse_args()
    result = check(args.repo.resolve(), args.ref, args.worktree)
    print(json.dumps(result, indent=2))
    return 1 if result["findings"] else 0


if __name__ == "__main__":
    sys.exit(main())
