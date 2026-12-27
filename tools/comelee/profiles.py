"""Resolve explicit Parry links through public start.gg profiles."""

import concurrent.futures
import json
import re
import sqlite3
import subprocess

from doubles import CACHE


def linked_users(node):
    if isinstance(node, dict):
        for link in node.get("linkedAccountsList") or []:
            if (
                link.get("provider") == 2
                and node.get("id")
                and re.fullmatch("user/[a-zA-Z0-9_-]+", link.get("slug", ""))
                and str(link.get("userId")).isdigit()
            ):
                yield "parry:" + node["id"], str(link["userId"]), link["slug"]
        for value in node.values():
            yield from linked_users(value)
    elif isinstance(node, list):
        for value in node:
            yield from linked_users(value)


def links(db):
    for (page,) in db.execute(
        "select html from source_pages where page_type in ('parry-event','parry-bracket') and html like '%linkedAccountsList%'"
    ):
        if "window.__remixContext = " in page:
            data = json.JSONDecoder().raw_decode(
                page.split("window.__remixContext = ")[1]
            )[0]
            yield from linked_users(data["state"]["loaderData"])
    for path in CACHE.glob("parry-*"):
        yield from linked_users(json.loads(path.read_text()))


def profile(html, uid):
    raw = html.split('<script id="__NEXT_DATA__" type="application/json">')[1]
    user = json.JSONDecoder().raw_decode(raw)[0]["props"]["pageProps"]["user"]
    if str(user["id"]) != uid or not (user.get("player") or {}).get("id"):
        raise ValueError("user mismatch or missing player")
    return "startgg:player:" + str(user["player"]["id"])


def get_profile(pair):
    uid, slug = pair
    path = CACHE / ("profile-" + uid)
    if path.exists():
        return
    try:
        html = subprocess.check_output(
            [
                "curl",
                "-fsSL",
                "--max-time",
                "25",
                "--retry",
                "1",
                "https://www.start.gg/" + slug,
            ]
        ).decode()
        path.write_text(profile(html, uid))
    except (ValueError, LookupError, subprocess.SubprocessError) as exc:
        print(uid, exc, flush=True)


if __name__ == "__main__":
    pairs = {
        (uid, slug) for _, uid, slug in links(sqlite3.connect("data/braacket.sqlite"))
    }
    print(len(pairs), flush=True)
    with concurrent.futures.ThreadPoolExecutor(4) as pool:
        list(pool.map(get_profile, pairs))
