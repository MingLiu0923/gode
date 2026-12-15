#!/usr/bin/env python3
"""Generate readable bilingual (Chinese + English) release notes for Gode.

Three-tier priority:
  1. Hand-crafted notes inside <!-- release-notes --> ... <!-- /release-notes --> in PR body.
  2. Automatic LLM synthesis via GitHub Models (free tier using GITHUB_TOKEN with
     `models: read`) or an optional custom OpenAI-compatible API endpoint/key.
  3. Deterministic noise-filtered, categorized fallback so releases never fail.
"""

from __future__ import annotations

import argparse
import json
import os
import pathlib
import re
import subprocess
import sys
import urllib.error
import urllib.request
from typing import Any

DEFAULT_GITHUB_MODELS_URL = "https://models.github.ai/inference"
DEFAULT_GITHUB_MODELS = ("openai/gpt-4.1-mini", "openai/gpt-4o-mini")

HTML_COMMENT_RE = re.compile(r"<!--.*?-->", re.S)
RELEASE_NOTES_BLOCK_RE = re.compile(
    r"<!--\s*release-notes\s*-->(.*?)<!--\s*/release-notes\s*-->", re.I | re.S
)
CONVENTIONAL_RE = re.compile(
    r"^(?P<kind>[a-z]+)(?:\((?P<scope>[^)]+)\))?!?:\s*(?P<desc>.+)$", re.I
)
NOISE_KINDS = {"test", "tests", "chore", "ci", "build", "style"}
MAX_PR_BODY_CHARS = 3500
MAX_COMMIT_CONTEXT_CHARS = 8500


def sanitize_release_markdown(text: str) -> str:
    """Strip outer markdown fences and demote accidental `## ` headings.

    `release.yml` splits CHANGELOG.md entries on `^##\\s+v`, so keeping subheadings
    at `###` or deeper guarantees verbatim extraction without premature truncation.
    """
    s = text.strip()
    fence = re.fullmatch(r"```(?:markdown|md)?\s*\n(.*?)\n```", s, re.S | re.I)
    if fence:
        s = fence.group(1).strip()

    out_lines: list[str] = []
    in_code = False
    for raw in s.splitlines():
        line = raw.rstrip()
        stripped = line.lstrip()
        if stripped.startswith("```") or stripped.startswith("~~~"):
            in_code = not in_code
            out_lines.append(line)
            continue
        if not in_code and re.match(r"^#{1,2}\s+", line):
            # Drop top-level version header if the model echoed `## v0.7.x (...)`
            if re.match(r"^#{1,2}\s+v?\d+\.\d+\.\d+\b", line):
                continue
            line = re.sub(r"^#{1,2}\s+", "### ", line)
        out_lines.append(line)

    cleaned = "\n".join(out_lines).strip()
    cleaned = re.sub(r"\n{3,}", "\n\n", cleaned)
    return cleaned


def extract_manual_pr_notes(pr_body: str) -> str:
    """Return hand-crafted release notes from PR body, or empty string if absent/template-only."""
    if not pr_body:
        return ""
    m = RELEASE_NOTES_BLOCK_RE.search(pr_body)
    if not m:
        return ""
    inner = HTML_COMMENT_RE.sub("", m.group(1)).strip()
    if not inner:
        return ""
    # Require at least one non-heading content line so empty headings don't count.
    has_content = any(
        ln.strip() and not ln.strip().startswith("#") for ln in inner.splitlines()
    )
    if not has_content:
        return ""
    return sanitize_release_markdown(inner)


def collect_commits(prev_tag: str, head_ref: str = "HEAD") -> list[dict[str, str]]:
    """Collect non-merge, non-release commits in prev_tag..head_ref."""
    rev_range = f"{prev_tag}..{head_ref}" if prev_tag else head_ref
    sep_field = "\x1f"
    sep_rec = "\x1e"
    fmt = f"%H{sep_field}%h{sep_field}%s{sep_field}%b{sep_rec}"
    try:
        raw = subprocess.check_output(
            ["git", "log", rev_range, f"--pretty=format:{fmt}", "--no-merges"],
            text=True,
            stderr=subprocess.DEVNULL,
        )
    except subprocess.CalledProcessError:
        return []

    commits: list[dict[str, str]] = []
    for rec in raw.split(sep_rec):
        rec = rec.strip()
        if not rec:
            continue
        parts = rec.split(sep_field)
        if len(parts) < 3:
            continue
        full_sha = parts[0].strip()
        short_sha = parts[1].strip()
        subject = parts[2].strip()
        body = parts[3].strip() if len(parts) > 3 else ""
        if not subject or subject.lower().startswith("chore(release):"):
            continue
        if subject.startswith("Merge pull request ") or subject.startswith("Merge branch "):
            continue
        commits.append(
            {
                "sha": full_sha,
                "short": short_sha,
                "subject": subject,
                "body": body,
            }
        )
    return commits


def build_llm_messages(
    tag: str,
    pr_number: str,
    pr_title: str,
    pr_author: str,
    pr_body: str,
    commits: list[dict[str, str]],
) -> list[dict[str, str]]:
    system_prompt = (
        "You write crisp, user-facing bilingual release notes for Gode, a native Go/multi-language desktop IDE.\n"
        "Strict formatting rules:\n"
        "1. Output ONLY two Markdown sections in this exact order: `### 中文` followed by `### English`.\n"
        "2. Under each section, write 2 to 6 concise bullet points in the style:\n"
        "   - **简短功能主题**：面向使用者的通俗说明，讲清楚带来了什么新体验或修掉了什么问题。\n"
        "   - **Short feature title**: Clear user-facing explanation of what improved or was fixed.\n"
        "3. Merge related commits into a single cohesive bullet instead of listing every commit 1-to-1.\n"
        "4. Omit purely internal test-only fixes (`test(...)`), CI/workflow housekeeping, and merge commits unless they affect end users.\n"
        "5. Never include raw commit hashes, never repeat the version heading (`## v...`), never use `#` or `##` headings, and never invent changes not grounded in the input.\n"
        "6. Keep both Chinese and English sections aligned in meaning and easy to scan inside an in-app update dialog."
    )

    user_parts: list[str] = [f"Target release: {tag}"]
    if pr_number or pr_title:
        by = f" by @{pr_author}" if pr_author else ""
        user_parts.append(f"Merged PR: #{pr_number} {pr_title}{by}".strip())

    clean_body = HTML_COMMENT_RE.sub("", pr_body or "").strip()
    if clean_body:
        if len(clean_body) > MAX_PR_BODY_CHARS:
            clean_body = clean_body[:MAX_PR_BODY_CHARS].rstrip() + "\n...(truncated)"
        user_parts.append("Merged PR description:\n" + clean_body)

    commit_lines: list[str] = []
    used = 0
    for c in commits:
        entry = f"- {c['subject']}"
        if c.get("body"):
            # Keep only the first 2 non-empty body lines per commit for concise context.
            body_lines = [
                ln.strip()
                for ln in c["body"].splitlines()
                if ln.strip()
                and not ln.strip().lower().startswith(
                    ("co-authored-by:", "signed-off-by:", "auto-release-")
                )
            ][:2]
            if body_lines:
                entry += " — " + " ".join(body_lines)[:240]
        if used + len(entry) + 1 > MAX_COMMIT_CONTEXT_CHARS:
            commit_lines.append("... (older commits truncated)")
            break
        commit_lines.append(entry)
        used += len(entry) + 1

    if commit_lines:
        user_parts.append("Commits included since previous release:\n" + "\n".join(commit_lines))

    return [
        {"role": "system", "content": system_prompt},
        {"role": "user", "content": "\n\n".join(user_parts)},
    ]


def is_valid_bilingual_notes(notes: str) -> bool:
    if not notes:
        return False
    zh_m = re.search(r"^###\s+中文\s*$", notes, re.M)
    en_m = re.search(r"^###\s+English\s*$", notes, re.M)
    if not zh_m or not en_m or zh_m.start() >= en_m.start():
        return False
    zh_body = notes[zh_m.end() : en_m.start()].strip()
    en_body = notes[en_m.end() :].strip()
    return ("- " in zh_body or "* " in zh_body) and ("- " in en_body or "* " in en_body)


def call_chat_completions(
    base_url: str,
    api_key: str,
    model: str,
    messages: list[dict[str, str]],
    timeout: float = 35.0,
) -> str:
    endpoint = base_url.rstrip("/")
    if not endpoint.endswith("/chat/completions"):
        endpoint += "/chat/completions"
    payload = json.dumps(
        {
            "model": model,
            "messages": messages,
            "temperature": 0.2,
            "max_tokens": 1200,
        }
    ).encode("utf-8")
    req = urllib.request.Request(
        endpoint,
        data=payload,
        method="POST",
        headers={
            "Authorization": f"Bearer {api_key}",
            "Content-Type": "application/json",
            "Accept": "application/json",
            "User-Agent": "gode-release-notes-bot",
        },
    )
    with urllib.request.urlopen(req, timeout=timeout) as resp:
        data: dict[str, Any] = json.loads(resp.read().decode("utf-8"))
    choices = data.get("choices") or []
    if not choices:
        return ""
    msg = choices[0].get("message") or {}
    content = msg.get("content")
    if isinstance(content, str):
        return content
    if isinstance(content, list):
        return "".join(
            part.get("text", "")
            for part in content
            if isinstance(part, dict) and part.get("type") == "text"
        )
    return ""


def generate_llm_notes(
    tag: str,
    pr_number: str,
    pr_title: str,
    pr_author: str,
    pr_body: str,
    commits: list[dict[str, str]],
) -> str:
    custom_key = os.environ.get("RELEASE_NOTES_API_KEY", "").strip()
    custom_url = os.environ.get("RELEASE_NOTES_BASE_URL", "").strip()
    custom_model = os.environ.get("RELEASE_NOTES_MODEL", "").strip()
    gh_token = os.environ.get("GH_TOKEN", "").strip() or os.environ.get("GITHUB_TOKEN", "").strip()

    if custom_key:
        api_key = custom_key
        base_url = custom_url or DEFAULT_GITHUB_MODELS_URL
        models = (custom_model,) if custom_model else DEFAULT_GITHUB_MODELS
    elif gh_token:
        api_key = gh_token
        base_url = custom_url or DEFAULT_GITHUB_MODELS_URL
        models = (custom_model,) if custom_model else DEFAULT_GITHUB_MODELS
    else:
        return ""

    messages = build_llm_messages(tag, pr_number, pr_title, pr_author, pr_body, commits)
    for model in models:
        try:
            raw = call_chat_completions(base_url, api_key, model, messages)
            cleaned = sanitize_release_markdown(raw)
            if is_valid_bilingual_notes(cleaned):
                print(f"release-notes: generated bilingual notes via {model}", file=sys.stderr)
                return cleaned
            print(
                f"release-notes: model {model} returned invalid bilingual format; trying fallback",
                file=sys.stderr,
            )
        except urllib.error.HTTPError as err:
            detail = ""
            try:
                detail = err.read().decode("utf-8", errors="replace")[:200]
            except Exception:
                pass
            print(
                f"release-notes: {model} HTTP {err.code} ({detail}); trying fallback",
                file=sys.stderr,
            )
        except Exception as err:
            print(f"release-notes: {model} failed ({err}); trying fallback", file=sys.stderr)
    return ""


def parse_conventional(subject: str) -> tuple[str, str, str]:
    m = CONVENTIONAL_RE.match(subject.strip())
    if not m:
        return "", "", subject.strip()
    return m.group("kind").lower(), (m.group("scope") or "").strip(), m.group("desc").strip()


def build_fallback_notes(
    pr_number: str,
    pr_title: str,
    pr_author: str,
    commits: list[dict[str, str]],
) -> str:
    """Clean, noise-filtered bilingual fallback when LLM inference is unavailable."""
    raw_items: list[tuple[str, str]] = []
    seen: set[str] = set()

    def add_item(subject: str, suffix: str = "") -> None:
        kind, scope, desc = parse_conventional(subject)
        if kind in NOISE_KINDS:
            return
        norm = desc.lower()
        if norm in seen or not desc:
            return
        seen.add(norm)
        label_prefix = f"({scope}) " if scope else ""
        raw_items.append((kind, f"{label_prefix}{desc}{suffix}"))

    if pr_number and pr_title:
        by = f" by @{pr_author}" if pr_author else ""
        add_item(pr_title, f" (#{pr_number}{by})")

    for c in commits:
        subj = c["subject"]
        if pr_number and f"(#{pr_number})" in subj:
            continue
        add_item(subj)

    # If every commit was filtered as internal noise, keep a clean maintenance entry.
    if not raw_items:
        return (
            "### 中文\n\n"
            "- **常规维护与稳定性优化**：包含内部测试完善与日常维护更新。\n\n"
            "### English\n\n"
            "- **Maintenance & Stability**: Includes internal test improvements and routine maintenance."
        )

    zh_tags = {
        "feat": "新增",
        "fix": "修复",
        "perf": "性能",
        "refactor": "优化",
        "docs": "文档",
    }
    en_tags = {
        "feat": "New",
        "fix": "Fixed",
        "perf": "Performance",
        "refactor": "Improved",
        "docs": "Docs",
    }
    order = {"feat": 0, "fix": 1, "perf": 2, "refactor": 3, "docs": 4}
    raw_items.sort(key=lambda item: order.get(item[0], 5))

    zh_lines = [f"- **{zh_tags.get(k, '更新')}**：{desc}" for k, desc in raw_items]
    en_lines = [f"- **{en_tags.get(k, 'Update')}**: {desc}" for k, desc in raw_items]
    return "### 中文\n\n" + "\n".join(zh_lines) + "\n\n### English\n\n" + "\n".join(en_lines)


def generate_release_notes(
    tag: str,
    prev_tag: str,
    pr_number: str = "",
    pr_title: str = "",
    pr_author: str = "",
    pr_body: str = "",
    commits: list[dict[str, str]] | None = None,
    disable_llm: bool = False,
) -> str:
    manual = extract_manual_pr_notes(pr_body)
    if manual:
        print("release-notes: using hand-crafted PR release notes block", file=sys.stderr)
        return manual

    if commits is None:
        commits = collect_commits(prev_tag)

    if not disable_llm:
        ai_notes = generate_llm_notes(tag, pr_number, pr_title, pr_author, pr_body, commits)
        if ai_notes:
            return ai_notes

    print("release-notes: using categorized fallback notes", file=sys.stderr)
    return build_fallback_notes(pr_number, pr_title, pr_author, commits)


def prepend_changelog(changelog_path: pathlib.Path, tag: str, date: str, notes: str) -> None:
    old_body = ""
    if changelog_path.exists():
        existing = changelog_path.read_text(encoding="utf-8").splitlines()
        if existing and existing[0].strip() == "# Changelog":
            existing = existing[1:]
        old_body = "\n".join(existing).lstrip("\n")

    section = f"## {tag} ({date})\n\n{notes.strip()}\n"
    out = "# Changelog\n\n" + section + ("\n" + old_body if old_body else "")
    if not out.endswith("\n"):
        out += "\n"
    changelog_path.write_text(out, encoding="utf-8")


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="Generate bilingual release notes for Gode.")
    parser.add_argument("--tag", required=True, help="Release tag (e.g. v0.7.14)")
    parser.add_argument("--date", default="", help="Release date YYYY-MM-DD (required with --prepend)")
    parser.add_argument("--prev-tag", default="", help="Previous git tag for commit range")
    parser.add_argument("--prepend", default="", help="Path to CHANGELOG.md to prepend")
    parser.add_argument("--no-llm", action="store_true", help="Skip LLM call and use fallback only")
    args = parser.parse_args(argv)

    notes = generate_release_notes(
        tag=args.tag,
        prev_tag=args.prev_tag,
        pr_number=os.environ.get("PR_NUMBER", "").strip(),
        pr_title=os.environ.get("PR_TITLE", "").strip(),
        pr_author=os.environ.get("PR_AUTHOR", "").strip(),
        pr_body=os.environ.get("PR_BODY", ""),
        disable_llm=args.no_llm,
    )
    if args.prepend:
        if not args.date:
            raise SystemExit("--date is required with --prepend")
        prepend_changelog(pathlib.Path(args.prepend), args.tag, args.date, notes)
    else:
        sys.stdout.write(notes + "\n")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
