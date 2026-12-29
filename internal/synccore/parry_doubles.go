package synccore

import (
	"errors"
	"fmt"
	"strings"

	"braacketreplacement/tools/comelee"
)

func (r *Repository) loadDoublesImports(imported map[string]bool, initialize bool) error {
	var ready bool
	if err := r.db.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE name='doubles_resolved_members')").Scan(&ready); err != nil {
		return err
	}
	if !ready && !initialize {
		return nil
	}
	if !ready {
		tx, err := r.db.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if _, err = tx.Exec(comelee.DoublesSchema); err != nil {
			return err
		}
		if err = tx.Commit(); err != nil {
			return err
		}
	}
	rows, err := r.db.Query("SELECT id,url FROM doubles_events WHERE id LIKE 'parry:%'")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, url string
		if err := rows.Scan(&id, &url); err != nil {
			return err
		}
		imported[id], imported[url] = true, true
	}
	return rows.Err()
}

// Link after all singles imports, including accounts that first entered doubles
// on an earlier night. Never replace a reviewed or previously resolved link.
func (r *Repository) linkDoublesAccounts() error {
	_, err := r.db.Exec(`
 WITH accounts AS (
 SELECT DISTINCT player_id FROM doubles_members
 WHERE player_id LIKE 'parry:%' AND NOT EXISTS(SELECT 1 FROM doubles_review WHERE account=doubles_members.player_id)
 EXCEPT SELECT player_id FROM doubles_player_links
 ), candidates(account,id) AS (
 SELECT a.player_id,p.id FROM accounts a JOIN players p ON p.braacket_league_player_id=a.player_id
 UNION SELECT a.player_id,i.canonical_player_id FROM accounts a JOIN player_identity_aliases i ON i.alias_type='league_id' AND i.alias_value=a.player_id
 UNION SELECT a.player_id,t.canonical_player_id FROM accounts a JOIN tournament_players t ON t.braacket_league_player_id=a.player_id WHERE t.canonical_player_id IS NOT NULL
 )
 INSERT INTO doubles_player_links(player_id,canonical_player_id,method)
 SELECT account,min(id),'account' FROM candidates GROUP BY account HAVING count(*)=1`)
	return err
}

func (s *Service) importDoublesEvent(runID int, url, id string, imported map[string]bool) (int, error) {
	if err := s.repo.IncrementRunCounter(runID, "discovered_count", 1); err != nil {
		return 0, err
	}
	imported[url] = true
	added, err := s.syncDoublesEvent(url, id)
	if err != nil {
		return 0, errors.Join(fmt.Errorf("%s: %w", url, err), s.repo.IncrementRunCounter(runID, "failed_count", 1))
	}
	if !added {
		return 0, s.repo.IncrementRunCounter(runID, "skipped_count", 1)
	}
	imported["parry:"+id] = true
	return 1, s.repo.IncrementRunCounter(runID, "imported_count", 1)
}

func (s *Service) syncDoublesEvent(url, id string) (bool, error) {
	page := s.session.FetchHTML(url, "")
	if !page.OK || page.HTML == nil {
		return false, fetchOutcomeError(page, url)
	}
	e, err := ParseParryEventPage(*page.HTML)
	if err != nil {
		return false, err
	}
	if id == "" || e.ID != id || e.State != parryCompleted || e.EntrantSize != 2 || e.Game.Name == "" {
		return false, errors.New("unexpected Parry doubles event")
	}
	if e.Game.Name != "Super Smash Bros. Melee" {
		return false, nil
	}
	date := parryDate(e.StartDate.Seconds)
	if date == "" {
		date = e.TournamentDate
	}
	if date == "" {
		return false, errors.New("missing doubles date")
	}
	var brackets []ParryBracket
	for _, phase := range e.PhasesList {
		if len(phase.BracketsList) == 0 {
			return false, errors.New("missing doubles brackets")
		}
		for _, preview := range phase.BracketsList {
			if !parrySafeSlug.MatchString(phase.Slug) || !parrySafeSlug.MatchString(preview.Slug) || preview.State != parryCompleted {
				return false, errors.New("invalid or unfinished doubles bracket")
			}
			link := url + "/" + parryBracketSelector(phase, preview)
			page := s.session.FetchHTML(link, url)
			if !page.OK || page.HTML == nil {
				return false, fetchOutcomeError(page, link)
			}
			b, err := ParseParryBracketPage(*page.HTML)
			if err != nil {
				return false, err
			}
			if b.ID != preview.ID {
				return false, errors.New("wrong doubles bracket")
			}
			brackets = append(brackets, b)
		}
	}
	name := e.TournamentName + " - " + e.Name
	added, err := s.repo.saveDoubles("parry:"+id, name, date, url, brackets)
	if added && err == nil && s.onSeriesImport != nil {
		s.onSeriesImport(date, name, true)
	}
	return added, err
}

func (r *Repository) saveDoubles(id, name, date, url string, brackets []ParryBracket) (bool, error) {
	tx, err := r.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	if _, err = tx.Exec("INSERT INTO doubles_events(id,name,date,url) VALUES(?,?,?,?)", id, name, date, url); err != nil {
		return false, err
	}
	members := map[string]string{}
	teams := map[string]bool{}
	sets := 0
	for _, b := range brackets {
		seeds := map[string]string{}
		for _, seed := range b.SeedsList {
			if seed.EventEntrant == nil || seed.EventEntrant.Entrant == nil {
				continue
			}
			team := seed.EventEntrant.Entrant
			if seed.ID == "" || seeds[seed.ID] != "" || team.ID == "" || len(team.UsersList) != 2 || team.UsersList[0].ID == team.UsersList[1].ID {
				return false, errors.New("invalid doubles team")
			}
			seeds[seed.ID] = team.ID
			for _, u := range team.UsersList {
				if strings.TrimSpace(u.ID) == "" {
					return false, errors.New("missing Parry account")
				}
				if members[u.ID] == team.ID {
					continue
				}
				if teams[team.ID] || members[u.ID] != "" {
					return false, errors.New("conflicting doubles rosters")
				}
				members[u.ID] = team.ID
				if _, err = tx.Exec("INSERT INTO doubles_members(event_id,team_id,player_id,tag) VALUES(?,?,?,?)", id, team.ID, "parry:"+u.ID, u.GamerTag); err != nil {
					return false, err
				}
			}
			teams[team.ID] = true
		}
		for _, m := range b.MatchesList {
			if m.State != parryCompleted || len(m.SlotsList) != 2 {
				continue
			}
			w, l := m.SlotsList[0], m.SlotsList[1]
			if w.Placement == l.Placement || w.SeedID == "" || l.SeedID == "" {
				continue
			}
			if w.Placement > l.Placement {
				w, l = l, w
			}
			if m.ID == "" || seeds[w.SeedID] == "" || seeds[l.SeedID] == "" {
				return false, errors.New("missing doubles match or team")
			}
			if _, err = tx.Exec("INSERT INTO doubles_sets(event_id,set_id,winner,loser,winner_score,loser_score,dq) VALUES(?,?,?,?,?,?,?)", id, m.ID, seeds[w.SeedID], seeds[l.SeedID], w.Score, l.Score, w.State == 3 || l.State == 3); err != nil {
				return false, err
			}
			sets++
		}
	}
	if sets == 0 {
		return false, errors.New("no completed doubles sets")
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}
