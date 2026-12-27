"""Follow copied Braacket links using a dedicated Safari document on macOS."""

from pathlib import Path
import re
import sqlite3
import subprocess
import time
from html import unescape

SCRIPT = """
on run argv
tell application "Safari"
make new document with properties {URL:"about:blank"}
set wid to id of front window
set doc to a reference to tab 1 of window id wid
set URL of doc to item 1 of argv
try
repeat 12 times
delay 0.5
set markup to source of doc
if markup contains "Exported from" or markup contains "Tournament imported from" then exit repeat
end repeat
close doc
return markup
on error msg
close doc
error msg
end try
end tell
end run
"""
db = sqlite3.connect("data/braacket.sqlite")
db.executescript(Path(__file__).with_name("schema.sql").read_text())
rows = db.execute("""SELECT tournament_id,html FROM source_pages JOIN tournaments
 ON tournaments.id=tournament_id WHERE page_type='tournament' AND league_slug='comelee'
 AND tournament_id NOT IN (SELECT tournament_id FROM tournament_sources)""").fetchall()
for (
    tid,
    url,
) in db.execute("""SELECT t.id,t.url FROM tournaments t JOIN source_pages p ON p.tournament_id=t.id
    WHERE t.league_slug='comelee' AND p.page_type='manual-html-extraction-json'
    AND t.id NOT IN (SELECT tournament_id FROM tournament_sources)"""):
    rows.append((tid, f'Tournament imported from Braacket<br /><a href="{url}">'))
for tid, page in rows:
    seen = set()
    while match := re.search(
        r"""(?:Tournament imported|Exported) from [^\n]+<br\s*/?>\s*<a href=['"]([^'"]+)""",
        page,
    ):
        url = unescape(match[1])
        if url in seen:
            break
        seen.add(url)
        print(tid, url, flush=True)
        if re.fullmatch(r"https://braacket.com/tournament/[a-fA-F0-9-]+", url):
            page = subprocess.check_output(["osascript", "-e", SCRIPT, url], text=True)
            time.sleep(0.5)
        else:
            if re.match(
                r"https?://(?:[\w.-]+\.)?(?:start\.gg|smash\.gg|parry\.gg|challonge\.com)/",
                url,
            ):
                db.execute(
                    "INSERT OR IGNORE INTO tournament_sources VALUES (?,?)", (tid, url)
                )
                db.commit()
            break
