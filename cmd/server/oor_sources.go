package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"braacketreplacement/internal/synccore"
)

type oorFetch func(string) ([]byte, error)

func (c *oorPreviews) preview(ctx context.Context, link string) (*oorPreview, error) {
	ctx, cancel := context.WithTimeout(ctx, 55*time.Second)
	defer cancel()
	client := http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) > 4 || req.URL.Scheme != "https" || req.URL.Host != via[0].URL.Host || req.URL.User != nil {
			return http.ErrUseLastResponse
		}
		return nil
	}}
	return c.extract(link, func(address string) ([]byte, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
		if err != nil {
			return nil, err
		}
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			return nil, fmt.Errorf("bracket provider returned %s", resp.Status)
		}
		const limit = 16 << 20
		data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
		if len(data) > limit {
			return nil, errors.New("bracket page too large")
		}
		return data, err
	})
}

var oorSlug = regexp.MustCompile("^[a-zA-Z0-9_-]+$")

func oorEventURL(link string) (string, error) {
	invalid := errors.New("paste a Parry or start.gg singles event link, including the event slug")
	u, err := url.Parse(strings.TrimSpace(link))
	if err != nil || u.Scheme != "https" || u.User != nil {
		return "", invalid
	}
	path := strings.Split(strings.Trim(u.Path, "/"), "/")
	switch strings.ToLower(u.Host) {
	case "parry.gg":
		if len(path) < 2 || !oorSlug.MatchString(path[0]) || !oorSlug.MatchString(path[1]) {
			return "", invalid
		}
		return "https://parry.gg/" + strings.Join(path[:2], "/"), nil
	case "start.gg", "www.start.gg":
		if len(path) < 4 || path[0] != "tournament" || path[2] != "event" || !oorSlug.MatchString(path[1]) || !oorSlug.MatchString(path[3]) {
			return "", invalid
		}
		return "https://www.start.gg/" + strings.Join(path[:4], "/"), nil
	default:
		return "", invalid
	}
}

func (c *oorPreviews) extract(link string, fetch oorFetch) (*oorPreview, error) {
	root, err := oorEventURL(link)
	if err != nil {
		return nil, err
	}
	if p := c.byURL(root); p != nil {
		return p, nil
	}
	p := &oorPreview{oorEvent: oorEvent{URL: root}, Entrants: map[string]*oorEntrant{}}
	if slug, ok := strings.CutPrefix(root, "https://www.start.gg/"); ok {
		err = p.startGG(fetch, strings.Split(slug, "/")[1], slug)
	} else {
		err = p.parry(fetch)
	}
	if err != nil {
		return nil, err
	}
	if len(p.Entrants) == 0 || !isDateValue(p.Date) {
		return nil, errors.New("could not find a dated event with completed, non-DQ matches")
	}
	if err := c.remember(p); err != nil {
		return nil, err
	}
	return p, nil
}

func (p *oorPreview) addSet(round, left, right, leftTag, rightTag, winner string, a, b *int) {
	if left == right || leftTag == "" || rightTag == "" || (winner != left && winner != right) || (a != nil && *a < 0) || (b != nil && *b < 0) {
		return
	}
	add := func(id, tag, opponent string, x, y *int) {
		entry := p.Entrants[id]
		if entry == nil {
			entry = &oorEntrant{Tag: tag}
			p.Entrants[id] = entry
		}
		m := oorMatch{Opponent: opponent, Round: round, Won: id == winner}
		if x != nil && y != nil && *x != *y {
			m.Score = fmt.Sprintf("%d–%d", *x, *y)
		}
		entry.Matches = append(entry.Matches, m)
	}
	add(left, leftTag, rightTag, a, b)
	add(right, rightTag, leftTag, b, a)
}

func (p *oorPreview) parry(fetch oorFetch) error {
	data, err := fetch(p.URL)
	if err != nil {
		return err
	}
	e, err := synccore.ParseParryEventPage(string(data))
	if err != nil {
		return err
	}
	if e.State != 4 || e.EntrantSize != 1 || e.Game.Name != "Super Smash Bros. Melee" || e.ID == "" {
		return errors.New("choose a completed Melee singles event")
	}
	p.key = "parry:" + e.ID
	p.Name = e.TournamentName
	p.Date = e.TournamentDate
	seen := map[string]bool{}
	for _, phase := range e.PhasesList {
		for _, summary := range phase.BracketsList {
			data, err := fetch(p.URL + "/" + url.PathEscape(phase.Slug) + "/" + url.PathEscape(summary.Slug))
			if err != nil {
				return err
			}
			b, err := synccore.ParseParryBracketPage(string(data))
			if err != nil {
				return err
			}
			for _, m := range synccore.ParrySinglesMatches(phase, b) {
				if seen[m.MatchKey] {
					continue
				}
				seen[m.MatchKey] = true
				p.addSet(strings.TrimSpace(phase.Name+" "+*m.RoundName), *m.Player1BraacketPlayerID, *m.Player2BraacketPlayerID, *m.Player1Name, *m.Player2Name, *m.WinnerBraacketPlayerID, m.Player1Score, m.Player2Score)
			}
		}
	}
	return nil
}

// Use the same public event and phase group endpoints as tools/doubles/importer.py.
func (p *oorPreview) startGG(fetch oorFetch, tournament, slug string) error {
	get := func(path string, out any) error {
		raw, err := fetch("https://api.smash.gg/" + path)
		if err != nil {
			return err
		}
		var response struct{ Entities json.RawMessage }
		if err = json.Unmarshal(raw, &response); err != nil {
			return err
		}
		return json.Unmarshal(response.Entities, out)
	}
	var root struct {
		Tournament struct {
			Name    string
			StartAt int64
		}
		Event []struct {
			ID, VideogameID, State, EntrantSizeMax int
			Slug                                   string
			StartAt                                int64
			TeamRosterSize                         *struct{ MaxPlayers int }
		}
	}
	if err := get("tournament/"+tournament+"?expand[]=event", &root); err != nil {
		return err
	}
	var eventID int
	for _, e := range root.Event {
		if e.Slug != slug || e.State != 3 || e.VideogameID != 1 || e.EntrantSizeMax > 1 || (e.TeamRosterSize != nil && e.TeamRosterSize.MaxPlayers > 1) {
			continue
		}
		eventID = e.ID
		start := e.StartAt
		if start == 0 {
			start = root.Tournament.StartAt
		}
		if start > 0 {
			loc, err := time.LoadLocation("America/Denver")
			if err != nil {
				return err
			}
			p.Date = time.Unix(start, 0).In(loc).Format("2006-01-02")
		}
		break
	}
	if eventID == 0 {
		return errors.New("choose a completed Melee singles event")
	}
	p.key = fmt.Sprintf("startgg:%d", eventID)
	p.Name = root.Tournament.Name
	var detail struct{ Groups []struct{ ID int } }
	if err := get(fmt.Sprintf("event/%d?expand[]=phase&expand[]=groups", eventID), &detail); err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, group := range detail.Groups {
		var bracket struct {
			Entrants []struct {
				ID             int
				Name           string
				ParticipantIDs []int
			}
			Sets []struct {
				ID                                      json.RawMessage
				State, Entrant1ID, Entrant2ID, WinnerID int
				Entrant1Score, Entrant2Score            *int
				FullRoundText                           string
			}
		}
		if err := get(fmt.Sprintf("phase_group/%d?expand[]=sets&expand[]=seeds&expand[]=entrants", group.ID), &bracket); err != nil {
			return err
		}
		tags := map[int]string{}
		for _, entry := range bracket.Entrants {
			if len(entry.ParticipantIDs) > 1 {
				return errors.New("choose a singles event")
			}
			tags[entry.ID] = entry.Name
		}
		for _, s := range bracket.Sets {
			if s.State != 3 || s.Entrant1ID == 0 || s.Entrant2ID == 0 || seen[string(s.ID)] {
				continue
			}
			seen[string(s.ID)] = true
			p.addSet(s.FullRoundText, strconv.Itoa(s.Entrant1ID), strconv.Itoa(s.Entrant2ID), tags[s.Entrant1ID], tags[s.Entrant2ID], strconv.Itoa(s.WinnerID), s.Entrant1Score, s.Entrant2Score)
		}
	}
	return nil
}
