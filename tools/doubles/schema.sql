CREATE TABLE IF NOT EXISTS tournament_sources(
 tournament_id INTEGER REFERENCES tournaments(id) ON DELETE CASCADE,
 url TEXT NOT NULL, PRIMARY KEY(tournament_id,url)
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

CREATE VIEW IF NOT EXISTS resolved_tournaments AS
SELECT t.*, COALESCE((
  SELECT s.url FROM tournament_sources s WHERE s.tournament_id=t.id
  ORDER BY (s.url LIKE 'https://www.start.gg/%') DESC, length(s.url) DESC, s.url LIMIT 1
), t.url) AS source_url FROM tournaments t;

CREATE TABLE IF NOT EXISTS braacket_event_sources(
  tournament_id INTEGER PRIMARY KEY REFERENCES tournaments(id) ON DELETE CASCADE,
  source_url TEXT NOT NULL
);
