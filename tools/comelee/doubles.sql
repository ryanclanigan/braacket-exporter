CREATE TABLE IF NOT EXISTS braacket_event_sources(
 tournament_id INTEGER PRIMARY KEY REFERENCES tournaments(id) ON DELETE CASCADE,
 source_url TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS doubles_events(
 id TEXT PRIMARY KEY, name TEXT NOT NULL, date TEXT NOT NULL, url TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS doubles_members(
 event_id TEXT REFERENCES doubles_events(id) ON DELETE CASCADE,
 team_id TEXT NOT NULL, player_id TEXT NOT NULL, tag TEXT NOT NULL,
 PRIMARY KEY(event_id,team_id,player_id)
);
CREATE TABLE IF NOT EXISTS doubles_sets(
 event_id TEXT REFERENCES doubles_events(id) ON DELETE CASCADE,
 set_id TEXT NOT NULL, winner TEXT NOT NULL, loser TEXT NOT NULL,
 winner_score INTEGER, loser_score INTEGER, dq INTEGER NOT NULL,
 PRIMARY KEY(event_id,set_id), CHECK(winner<>loser)
);
CREATE TABLE IF NOT EXISTS doubles_player_links(
 player_id TEXT PRIMARY KEY, canonical_player_id INTEGER REFERENCES players(id) ON DELETE CASCADE,
 method TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS doubles_review(
 account TEXT PRIMARY KEY, player_id INTEGER REFERENCES players(id),
 decision TEXT NOT NULL, reason TEXT NOT NULL,
 CHECK((decision='ignored' AND player_id IS NULL) OR
       (decision IN ('confirmed','provisional') AND player_id IS NOT NULL))
);
CREATE TABLE IF NOT EXISTS doubles_unassigned(
 event_id TEXT, account TEXT, tag TEXT, reason TEXT NOT NULL,
 PRIMARY KEY(event_id,account,tag)
);
DROP VIEW IF EXISTS doubles_resolved_members;
CREATE VIEW doubles_resolved_members AS
 SELECT m.*,CASE WHEN u.account IS NULL THEN l.canonical_player_id END canonical_player_id,
 CASE WHEN u.account IS NULL THEN l.method ELSE 'unassigned' END method
 FROM doubles_members m LEFT JOIN doubles_player_links l USING(player_id)
 LEFT JOIN doubles_unassigned u ON u.event_id=m.event_id AND u.account=m.player_id AND u.tag=m.tag;
DROP VIEW IF EXISTS doubles_records;
CREATE VIEW doubles_records AS
WITH results AS (
 SELECT event_id,winner team_id,1 win FROM doubles_sets WHERE dq=0
 UNION ALL
 SELECT event_id,loser,0 FROM doubles_sets WHERE dq=0
), appearances AS (
 SELECT coalesce('player:'||p.id,m.player_id) player_id,coalesce(p.name,m.tag) tag,r.event_id,r.win,
 row_number() over(partition by coalesce('player:'||p.id,m.player_id) order by e.date desc,e.id) recent
 FROM results r JOIN doubles_resolved_members m USING(event_id,team_id)
 JOIN doubles_events e ON e.id=r.event_id
 LEFT JOIN players p ON p.id=m.canonical_player_id
 WHERE m.method IS NOT 'unassigned' AND NOT EXISTS (SELECT 1 FROM doubles_review WHERE account=m.player_id AND decision='ignored')
)
SELECT player_id,max(case when recent=1 then tag end) tag,
 count(distinct event_id) events,sum(win) wins,count(*)-sum(win) losses,
 round(100.0*avg(win),2) win_pct FROM appearances GROUP BY player_id;

CREATE TABLE IF NOT EXISTS doubles_profiles(
 account TEXT PRIMARY KEY, tag TEXT, checked_at TEXT DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE IF NOT EXISTS doubles_display_names(
 player_id INTEGER PRIMARY KEY REFERENCES players(id) ON DELETE CASCADE,
 name TEXT NOT NULL CHECK(length(trim(name))>0)
);
DROP VIEW IF EXISTS doubles_rankings;
CREATE VIEW doubles_rankings AS
WITH profiles AS (
 SELECT coalesce('player:'||m.canonical_player_id,m.player_id) player_id,
        trim(p.tag) tag,max(e.date) last_played,p.account
 FROM doubles_resolved_members m JOIN doubles_events e ON e.id=m.event_id
 JOIN doubles_profiles p ON p.account=m.player_id
 WHERE m.method IS NOT 'unassigned' AND NOT EXISTS (SELECT 1 FROM doubles_review WHERE account=m.player_id AND decision='ignored')
 AND lower(trim(p.tag)) NOT IN ('','deleted user','deleted account','anonymous','unknown','guest','bye')
 AND lower(trim(p.tag)) NOT LIKE 'deleted user (%'
 GROUP BY 1,p.account
), active AS (
 SELECT *, row_number() over(partition by player_id order by last_played desc,account) choice
 FROM profiles
)
SELECT rank() over(order by r.win_pct desc,r.wins desc) rank,
 r.player_id,coalesce(d.name,a.tag) tag,r.events,r.wins,r.losses,r.win_pct
FROM doubles_records r JOIN active a USING(player_id)
LEFT JOIN doubles_display_names d ON r.player_id='player:'||d.player_id
WHERE a.choice=1 AND r.events>=5;
