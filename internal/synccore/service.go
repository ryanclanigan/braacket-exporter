package synccore

import (
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/url"
	"strings"
	"time"
)

type Service struct {
	onSeriesImport       func(date, name string, doubles bool)
	repo                 *Repository
	discovery            *DiscoveryService
	session              *BrowserSession
	listingURL           string
	retryPolicy          RetryPolicy
	maxTournamentRetries int
}

type importFailureError struct {
	message   string
	retryable bool
}

func (e *importFailureError) Error() string {
	return e.message
}

func NewService(repo *Repository, session *BrowserSession, config SyncConfig) *Service {
	discoveryConfig := DiscoveryConfig{
		ListingURL:       config.ListingURL,
		DiscoverPageSize: config.DiscoverPageSize,
		DiscoverMaxPages: config.DiscoverMaxPages,
		UserAgent:        config.HeaderProfile.UserAgent,
		AcceptLanguage:   config.HeaderProfile.AcceptLanguage,
	}
	maxTournamentRetries := config.MaxTournamentRetry
	if maxTournamentRetries < 1 {
		maxTournamentRetries = config.RetryPolicy.MaxTournamentRetries
	}
	return &Service{
		repo:                 repo,
		discovery:            NewDiscoveryService(repo, session.client, discoveryConfig),
		session:              session,
		listingURL:           config.ListingURL,
		retryPolicy:          config.RetryPolicy,
		maxTournamentRetries: maxTournamentRetries,
	}
}

func (s *Service) Discover() (int, error) {
	return s.discovery.Discover()
}

func (s *Service) Run() error {
	runID, err := s.repo.CreateRun("run")
	if err != nil {
		return err
	}
	log.Printf("[sync] Starting queue run")
	if err := s.prepareQueueForProcessing(); err != nil {
		_ = s.repo.FinishRun(runID, "failed", err.Error())
		return err
	}
	if err := s.processQueue(runID, false); err != nil {
		_ = s.repo.FinishRun(runID, "failed", err.Error())
		return err
	}
	return s.repo.FinishRun(runID, "succeeded", "Queue drained")
}

func (s *Service) SyncEvent(idOrURL string, force bool) error {
	if isParryURL(idOrURL) {
		return s.SyncParryEventSelected(idOrURL, force, nil)
	}
	runID, err := s.repo.CreateRun("event")
	if err != nil {
		return err
	}
	tournament, err := s.resolveOrDiscoverTournament(runID, idOrURL)
	if err != nil {
		_ = s.repo.FinishRun(runID, "failed", err.Error())
		return err
	}
	log.Printf("[sync] Importing one tournament: %s%s", s.describeTournament(tournament), forceSuffix(force))
	if force {
		if err := s.repo.ResetTournament(tournament.ID); err != nil {
			_ = s.repo.FinishRun(runID, "failed", err.Error())
			return err
		}
	} else if err := s.repo.QueueTournament(tournament.ID, true); err != nil {
		_ = s.repo.FinishRun(runID, "failed", err.Error())
		return err
	}
	tournament, err = s.repo.GetTournamentByID(tournament.ID)
	if err != nil {
		_ = s.repo.FinishRun(runID, "failed", err.Error())
		return err
	}
	if err := s.importTournament(runID, tournament); err != nil {
		_ = s.repo.FinishRun(runID, "failed", err.Error())
		return err
	}
	return s.repo.FinishRun(runID, "succeeded", fmt.Sprintf("Imported %s", tournament.BraacketID))
}

// SyncParryEvent imports every bracket exposed by one public Parry event URL.
// Each bracket is kept as an independent tournament because rankings operate on
// a bracket's matches, and a single Parry event can contain unrelated pools and
// finals.
func (s *Service) PreviewParryEvent(eventURL string) ([]ParryBracketPreview, error) {
	_, _, rootURL, err := ParseParryEventURL(eventURL)
	if err != nil {
		return nil, err
	}
	eventPage := s.session.FetchHTML(rootURL, "")
	if eventPage.HTML == nil || !eventPage.OK {
		return nil, fetchOutcomeError(eventPage, rootURL)
	}
	event, err := ParseParryEventPage(*eventPage.HTML)
	if err != nil {
		return nil, err
	}
	previews := []ParryBracketPreview{}
	imported := 0
	for _, phase := range event.PhasesList {
		for _, summary := range phase.BracketsList {
			previews = append(previews, ParryBracketPreview{ID: parryBracketID(rootURL, phase, summary), Phase: phase.Name, Bracket: summary.Name, Selector: parryBracketSelector(phase, summary)})
			imported++
		}
	}
	if imported == 0 {
		return nil, fmt.Errorf("Parry event has no brackets to import")
	}
	return previews, nil
}

// SyncParryEventSelected imports all configured Parry brackets. When selectors
// are supplied, they become the saved inclusion preference for this event.
func (s *Service) syncParryEventPerBracket(eventURL string, force bool, selectors []string) error {
	_, _, rootURL, err := ParseParryEventURL(eventURL)
	if err != nil {
		return err
	}
	runID, err := s.repo.CreateRun("parry-event")
	if err != nil {
		return err
	}
	finishFailure := func(err error) error { _ = s.repo.FinishRun(runID, "failed", err.Error()); return err }

	log.Printf("[sync] Fetching Parry event: %s", rootURL)
	eventPage := s.session.FetchHTML(rootURL, "")
	if eventPage.HTML == nil || !eventPage.OK {
		return finishFailure(fetchOutcomeError(eventPage, rootURL))
	}
	event, err := ParseParryEventPage(*eventPage.HTML)
	if err != nil {
		return finishFailure(err)
	}
	selected := map[string]bool{}
	for _, selector := range selectors {
		selected[strings.TrimSpace(selector)] = true
	}
	if len(selectors) > 0 && len(selected) == 0 {
		return finishFailure(fmt.Errorf("select at least one Parry bracket"))
	}
	if len(selected) > 0 {
		available := map[string]bool{}
		for _, phase := range event.PhasesList {
			for _, bracket := range phase.BracketsList {
				available[parryBracketSelector(phase, bracket)] = true
			}
		}
		for selector := range selected {
			if !available[selector] {
				return finishFailure(fmt.Errorf("Parry bracket %q was not found in this event", selector))
			}
		}
	}
	imported := 0
	for _, phase := range event.PhasesList {
		for _, summary := range phase.BracketsList {
			bracketURL := rootURL + "/" + phase.Slug + "/" + summary.Slug
			bracketID := parryBracketID(rootURL, phase, summary)
			name := strings.TrimSpace(event.TournamentName + " - " + event.Name + " - " + phase.Name + " - " + summary.Name)
			tournament, err := s.repo.UpsertDiscoveredTournament(runID, DiscoveredTournament{BraacketID: bracketID, URL: bracketURL, Name: stringPointer(name)})
			if err != nil {
				return finishFailure(err)
			}
			enabled, configured, err := s.repo.ParryBracketImportEnabled(bracketID)
			if err != nil {
				return finishFailure(err)
			}
			if len(selectors) > 0 {
				enabled = selected[parryBracketSelector(phase, summary)]
				if err := s.repo.SetParryBracketImportEnabled(bracketID, enabled); err != nil {
					return finishFailure(err)
				}
			} else if !configured {
				enabled = true
			}
			if !enabled {
				if err := s.repo.ResetTournament(tournament.ID); err != nil {
					return finishFailure(err)
				}
				continue
			}
			if force {
				if err := s.repo.ResetTournament(tournament.ID); err != nil {
					return finishFailure(err)
				}
			}
			if err := s.importParryBracket(runID, tournament, rootURL, *eventPage.HTML, eventPage.Status, event, phase, bracketURL); err != nil {
				return finishFailure(err)
			}
			imported++
		}
	}
	if imported == 0 {
		return finishFailure(fmt.Errorf("Parry event has no brackets to import"))
	}
	return s.repo.FinishRun(runID, "succeeded", fmt.Sprintf("Imported %d Parry bracket(s)", imported))
}

// SyncParryEventSelected stores every selected phase in one event-level tournament.
// Historical per-bracket Parry records are intentionally not migrated.
func (s *Service) SyncParryEventSelected(eventURL string, force bool, selectors []string) error {
	return s.syncParryEventSelected(eventURL, force, selectors, nil)
}

func (s *Service) syncParryEventSelected(eventURL string, force bool, selectors []string, seriesPreferences map[string]bool) error {
	_, _, rootURL, err := ParseParryEventURL(eventURL)
	if err != nil {
		return err
	}
	runID, err := s.repo.CreateRun("parry-event")
	if err != nil {
		return err
	}
	fail := func(err error) error { _ = s.repo.FinishRun(runID, "failed", err.Error()); return err }
	page := s.session.FetchHTML(rootURL, "")
	if page.HTML == nil || !page.OK {
		return fail(fetchOutcomeError(page, rootURL))
	}
	event, err := ParseParryEventPage(*page.HTML)
	if err != nil {
		return fail(err)
	}
	if seriesPreferences != nil {
		if event.State != parryCompleted {
			return fail(fmt.Errorf("Parry event is still incomplete"))
		}
		switch s.repo.leagueSlug {
		case amateurLeague:
			selectors, err = amateurSelectors(event, seriesPreferences)
			if err == nil {
				duplicate, checkErr := s.repo.hasBraacketAmateurEdition(event)
				if checkErr != nil {
					return fail(checkErr)
				}
				if duplicate {
					err = errAlreadyOnBraacket
				}
			}
			if errors.Is(err, errNoAmateur) || errors.Is(err, errAlreadyOnBraacket) {
				if finishErr := s.repo.FinishRun(runID, "succeeded", err.Error()); finishErr != nil {
					return finishErr
				}
				return errNoAmateur
			}
		case "comelee":
			if (event.Game.Name != "" && !strings.EqualFold(event.Game.Name, "Super Smash Bros. Melee")) || event.EntrantSize > 1 {
				if err := s.repo.FinishRun(runID, "succeeded", "Skipped non-Melee or team event"); err != nil {
					return err
				}
				return errNotMeleeSingles
			}
			var main []ParryPhase
			for _, phase := range event.PhasesList {
				if !amateurName(phase.Name) && !amateurName(event.Name) {
					main = append(main, phase)
				}
			}
			// Keep all phases on the event for saving explicit exclusions.
			filtered := event
			filtered.PhasesList = main
			selectors, err = parrySeriesSelectors(filtered, seriesPreferences)
		default:
			selectors, err = parrySeriesSelectors(event, seriesPreferences)
		}
		if err != nil {
			return fail(err)
		}
	}
	eventID := "parry:" + strings.ReplaceAll(strings.TrimPrefix(rootURL, "https://"), "/", ":")
	// Preferences and tournament keys are globally unique, even when two leagues
	// select different brackets from the same event.
	if s.repo.leagueSlug == "comeleeammy" {
		eventID += ":comeleeammy"
	}
	chosen := map[string]bool{}
	for _, selector := range selectors {
		chosen[strings.TrimSpace(selector)] = true
	}
	for _, phase := range event.PhasesList {
		for _, bracket := range phase.BracketsList {
			selector := parryBracketSelector(phase, bracket)
			if len(chosen) > 0 {
				if err := s.repo.SetParryEventBracketImportEnabled(eventID, selector, chosen[selector]); err != nil {
					return fail(err)
				}
			}
			if _, ok := chosen[selector]; len(chosen) > 0 && !ok {
				continue
			}
		}
	}
	name := strings.TrimSpace(event.TournamentName + " - " + event.Name)
	tournament, err := s.repo.UpsertDiscoveredTournament(runID, DiscoveredTournament{BraacketID: eventID, URL: rootURL, Name: stringPointer(name)})
	if err != nil {
		return fail(err)
	}
	if force {
		if err := s.repo.ResetTournament(tournament.ID); err != nil {
			return fail(err)
		}
		tournament, _ = s.repo.GetTournamentByID(tournament.ID)
	}
	attemptID, err := s.repo.BeginAttempt(runID, tournament.ID, 0)
	if err != nil {
		return fail(err)
	}
	statuses := []*int{page.Status}
	pages := 1
	parsed := ParsedTournament{BraacketID: eventID, URL: rootURL, Name: stringPointer(name)}
	if err := s.repo.StoreSourcePage(runID, &tournament.ID, &attemptID, rootURL, "parry-event", page.Status, nil, nil, page.HTML); err != nil {
		return fail(err)
	}
	selectedCount := 0
	for _, phase := range event.PhasesList {
		for _, summary := range phase.BracketsList {
			selector := parryBracketSelector(phase, summary)
			enabled, _, err := s.repo.ParryEventBracketImportEnabled(eventID, selector)
			if err != nil {
				return fail(err)
			}
			if !enabled {
				continue
			}
			url := rootURL + "/" + phase.Slug + "/" + summary.Slug
			bracketPage := s.session.FetchHTML(url, rootURL)
			statuses = append(statuses, bracketPage.Status)
			if bracketPage.OK {
				pages++
			}
			if err := s.repo.StoreSourcePage(runID, &tournament.ID, &attemptID, url, "parry-bracket", bracketPage.Status, bracketPage.AntiBotClass, bracketPage.ErrorMessage, bracketPage.HTML); err != nil {
				return fail(err)
			}
			if !bracketPage.OK || bracketPage.HTML == nil {
				return s.finishParryAttempt(runID, tournament, attemptID, 1+selectedCount, pages, statuses, fetchOutcomeError(bracketPage, url))
			}
			bracket, err := ParseParryBracketPage(*bracketPage.HTML)
			if err != nil {
				return s.finishParryAttempt(runID, tournament, attemptID, 1+selectedCount, pages, statuses, err)
			}
			part := parseParryBracket(eventID+":"+selector, url, name, phase, bracket)
			parsed.Players = append(parsed.Players, part.Players...)
			parsed.Matches = append(parsed.Matches, part.Matches...)
			selectedCount++
		}
	}
	if selectedCount == 0 {
		return s.finishParryAttempt(runID, tournament, attemptID, 1, pages, statuses, fmt.Errorf("no Parry brackets are enabled"))
	}
	parsed.Players = dedupePlayers(parsed.Players)
	parsed.Matches = dedupeMatches(parsed.Matches)
	if (seriesPreferences != nil || s.repo.leagueSlug == "comeleeammy") && len(parsed.Matches) == 0 {
		return s.finishParryAttempt(runID, tournament, attemptID, 1+selectedCount, pages, statuses, fmt.Errorf("Parry event has no completed playable matches"))
	}
	if event.TournamentDate != "" {
		parsed.DateText = stringPointer(event.TournamentDate)
		parsed.TournamentDate = stringPointer(event.TournamentDate)
	}
	if err := s.repo.RewriteTournamentData(tournament.ID, attemptID, parsed); err != nil {
		return s.finishParryAttempt(runID, tournament, attemptID, 1+selectedCount, pages, statuses, err)
	}
	if err := s.repo.FinalizeAttempt(FinalizeAttemptParams{TournamentID: tournament.ID, AttemptID: attemptID, Status: "succeeded", RequestCount: 1 + selectedCount, PagesFetched: pages, HTTPStatuses: statuses}); err != nil {
		return fail(err)
	}
	if s.onSeriesImport != nil && parsed.TournamentDate != nil {
		s.onSeriesImport(*parsed.TournamentDate, name, false)
	}
	return s.repo.FinishRun(runID, "succeeded", fmt.Sprintf("Imported %d Parry bracket(s) into one tournament", selectedCount))
}

func (s *Service) SyncParryEvent(eventURL string, force bool) error {
	return s.SyncParryEventSelected(eventURL, force, nil)
}

func (s *Service) importParryBracket(runID int, tournament *TournamentRecord, eventURL string, eventHTML string, eventStatus *int, event ParryEvent, phase ParryPhase, bracketURL string) error {
	attemptID, err := s.repo.BeginAttempt(runID, tournament.ID, 0)
	if err != nil {
		return err
	}
	statuses := []*int{eventStatus}
	pagesFetched := 1
	if err := s.repo.StoreSourcePage(runID, &tournament.ID, &attemptID, eventURL, "parry-event", eventStatus, nil, nil, &eventHTML); err != nil {
		return err
	}
	page := s.session.FetchHTML(bracketURL, eventURL)
	statuses = append(statuses, page.Status)
	if page.OK {
		pagesFetched++
	}
	if err := s.repo.StoreSourcePage(runID, &tournament.ID, &attemptID, bracketURL, "parry-bracket", page.Status, page.AntiBotClass, page.ErrorMessage, page.HTML); err != nil {
		return err
	}
	if !page.OK || page.HTML == nil {
		return s.finishParryAttempt(runID, tournament, attemptID, 2, pagesFetched, statuses, fetchOutcomeError(page, bracketURL))
	}
	bracket, err := ParseParryBracketPage(*page.HTML)
	if err != nil {
		return s.finishParryAttempt(runID, tournament, attemptID, 2, pagesFetched, statuses, err)
	}
	parsed := parseParryBracket(tournament.BraacketID, bracketURL, event.TournamentName+" - "+event.Name, phase, bracket)
	if event.TournamentDate != "" {
		parsed.DateText = stringPointer(event.TournamentDate)
		parsed.TournamentDate = stringPointer(event.TournamentDate)
	}
	if len(parsed.Players) == 0 || len(parsed.Matches) == 0 {
		return s.finishParryAttempt(runID, tournament, attemptID, 2, pagesFetched, statuses, fmt.Errorf("Parry bracket has no completed playable matches"))
	}
	if err := s.repo.RewriteTournamentData(tournament.ID, attemptID, parsed); err != nil {
		return s.finishParryAttempt(runID, tournament, attemptID, 2, pagesFetched, statuses, err)
	}
	if err := s.repo.FinalizeAttempt(FinalizeAttemptParams{TournamentID: tournament.ID, AttemptID: attemptID, Status: "succeeded", RequestCount: 2, PagesFetched: pagesFetched, HTTPStatuses: statuses}); err != nil {
		return err
	}
	return s.repo.IncrementRunCounter(runID, "imported_count", 1)
}

func (s *Service) finishParryAttempt(runID int, tournament *TournamentRecord, attemptID, requestCount, pagesFetched int, statuses []*int, err error) error {
	message, class := err.Error(), "parry_import_error"
	if finalizeErr := s.repo.FinalizeAttempt(FinalizeAttemptParams{TournamentID: tournament.ID, AttemptID: attemptID, Status: "failed_terminal", ErrorClass: &class, ErrorMessage: &message, RequestCount: requestCount, PagesFetched: pagesFetched, HTTPStatuses: statuses}); finalizeErr != nil {
		return finalizeErr
	}
	_ = s.repo.IncrementRunCounter(runID, "failed_count", 1)
	return err
}

func isParryURL(value string) bool {
	parsed, err := url.Parse(value)
	return err == nil && strings.EqualFold(parsed.Hostname(), "parry.gg")
}

func fetchOutcomeError(outcome FetchOutcome, target string) error {
	if outcome.ErrorMessage != nil {
		return fmt.Errorf(*outcome.ErrorMessage)
	}
	return fmt.Errorf("request failed for %s", target)
}

func (s *Service) ResetEvent(idOrURL string) error {
	runID, err := s.repo.CreateRun("reset-event")
	if err != nil {
		return err
	}
	tournament, err := s.resolveOrDiscoverTournament(runID, idOrURL)
	if err != nil {
		_ = s.repo.FinishRun(runID, "failed", err.Error())
		return err
	}
	log.Printf("[sync] Resetting tournament: %s", s.describeTournament(tournament))
	if err := s.repo.ResetTournament(tournament.ID); err != nil {
		_ = s.repo.FinishRun(runID, "failed", err.Error())
		return err
	}
	return s.repo.FinishRun(runID, "succeeded", fmt.Sprintf("Reset %s", tournament.BraacketID))
}

func (s *Service) RequeueEvent(idOrURL string) error {
	runID, err := s.repo.CreateRun("requeue-event")
	if err != nil {
		return err
	}
	tournament, err := s.resolveOrDiscoverTournament(runID, idOrURL)
	if err != nil {
		_ = s.repo.FinishRun(runID, "failed", err.Error())
		return err
	}
	log.Printf("[sync] Requeueing tournament: %s", s.describeTournament(tournament))
	if err := s.repo.QueueTournament(tournament.ID, true); err != nil {
		_ = s.repo.FinishRun(runID, "failed", err.Error())
		return err
	}
	return s.repo.FinishRun(runID, "succeeded", fmt.Sprintf("Requeued %s", tournament.BraacketID))
}

func (s *Service) processQueue(runID int, force bool) error {
	pendingIDs, err := s.repo.ListPendingTournamentIDs(nowISO())
	if err != nil {
		return err
	}
	log.Printf("[sync] Queue contains %d tournament(s) ready to process", len(pendingIDs))
	for _, tournamentID := range pendingIDs {
		tournament, err := s.repo.GetTournamentByID(tournamentID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			return err
		}
		if !force && tournament.QueueState == "imported" {
			if err := s.repo.IncrementRunCounter(runID, "skipped_count", 1); err != nil {
				return err
			}
			log.Printf("[sync] Skipping already imported tournament: %s", s.describeTournament(tournament))
			continue
		}
		if err := s.importTournament(runID, tournament); err != nil {
			var importErr *importFailureError
			if errors.As(err, &importErr) && importErr.retryable {
				continue
			}
			return err
		}
	}
	return nil
}

func (s *Service) resolveOrDiscoverTournament(runID int, idOrURL string) (*TournamentRecord, error) {
	braacketID := idOrURL
	if strings.HasPrefix(idOrURL, "http://") || strings.HasPrefix(idOrURL, "https://") {
		braacketID = extractBraacketID(idOrURL)
		if braacketID == "" {
			return nil, fmt.Errorf("could not parse tournament id from %s", idOrURL)
		}
	}
	existing, err := s.repo.GetTournamentByBraacketID(braacketID)
	if err == nil {
		return existing, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	url := idOrURL
	if !strings.HasPrefix(idOrURL, "http://") && !strings.HasPrefix(idOrURL, "https://") {
		base := strings.TrimSuffix(s.listingURL, "/")
		base = strings.TrimSuffix(base, "/league/"+s.repo.leagueSlug+"/tournament")
		url = base + "/tournament/" + braacketID
	}
	return s.repo.UpsertDiscoveredTournament(runID, DiscoveredTournament{
		BraacketID: braacketID,
		URL:        url,
		Name:       nil,
	})
}

func (s *Service) importTournament(runID int, tournament *TournamentRecord) error {
	_, playersURL, matchesURL, err := BuildTournamentPageURLs(tournament.URL)
	if err != nil {
		return err
	}
	deadlineAt := time.Now().Add(s.retryPolicy.TournamentDeadline)
	attemptID, err := s.repo.BeginAttempt(runID, tournament.ID, tournament.RetryCount)
	if err != nil {
		return err
	}
	log.Printf("[sync] Processing tournament %s (attempt %d/%d)", s.describeTournament(tournament), tournament.RetryCount+1, s.maxTournamentRetries)

	statuses := []*int{}
	requestCount := 0
	pagesFetched := 0

	finishFailure := func(message string) error {
		retryable := tournament.RetryCount+1 < s.maxTournamentRetries
		var nextRetryAt *string
		if retryable {
			value := time.Now().Add(backoffDelay(s.retryPolicy, tournament.RetryCount+1)).UTC().Format(time.RFC3339Nano)
			nextRetryAt = &value
		}
		errorClass := "import_error"
		status := "failed_terminal"
		if retryable {
			status = "failed_retryable"
		}
		if err := s.repo.FinalizeAttempt(FinalizeAttemptParams{
			TournamentID: tournament.ID,
			AttemptID:    attemptID,
			Status:       status,
			Retryable:    retryable,
			ErrorClass:   &errorClass,
			ErrorMessage: &message,
			RequestCount: requestCount,
			PagesFetched: pagesFetched,
			HTTPStatuses: statuses,
			NextRetryAt:  nextRetryAt,
		}); err != nil {
			return err
		}
		if err := s.repo.IncrementRunCounter(runID, "failed_count", 1); err != nil {
			return err
		}
		if retryable {
			log.Printf("[sync] Import failed for %s: %s; retry scheduled at %s", s.describeTournament(tournament), message, valueOrEmpty(nextRetryAt, ""))
		} else {
			log.Printf("[sync] Import failed for %s: %s; marked terminal", s.describeTournament(tournament), message)
		}
		return &importFailureError{
			message:   message,
			retryable: retryable,
		}
	}

	log.Printf("[sync] Fetching overview page for %s", tournament.BraacketID)
	overview, err := s.fetchTournamentPage(runID, tournament.ID, attemptID, tournament.URL, "tournament", "")
	if err != nil {
		return finishFailure(err.Error())
	}
	requestCount += overview.AttemptCount
	statuses = append(statuses, overview.Status)
	if overview.OK {
		pagesFetched += 1
	}

	playerFragments, playerStatuses, playerRequests, playerPagesFetched, lastPlayerURL, err := s.fetchPlayerPages(runID, tournament.ID, attemptID, playersURL, tournament.URL, tournament.BraacketID)
	requestCount += playerRequests
	statuses = append(statuses, playerStatuses...)
	pagesFetched += playerPagesFetched
	if err != nil {
		return finishFailure(err.Error())
	}

	matchFragments, matchStatuses, matchRequests, matchPagesFetched, err := s.fetchMatchPages(runID, tournament.ID, attemptID, tournament.URL, matchesURL, valueOrEmpty(lastPlayerURL, playersURL), tournament.BraacketID)
	requestCount += matchRequests
	statuses = append(statuses, matchStatuses...)
	pagesFetched += matchPagesFetched
	if err != nil {
		return finishFailure(err.Error())
	}

	if time.Now().After(deadlineAt) {
		return finishFailure(fmt.Sprintf("tournament deadline exceeded for %s", tournament.BraacketID))
	}
	if overview.HTML == nil || len(playerFragments) == 0 || len(matchFragments) == 0 {
		return finishFailure(fmt.Sprintf("missing HTML pages for %s", tournament.BraacketID))
	}

	parsed, err := ParseTournamentPages(tournament.URL, *overview.HTML, strings.Join(playerFragments, "\n"), strings.Join(matchFragments, "\n"))
	if err != nil {
		return finishFailure(err.Error())
	}
	log.Printf("[sync] Parsed %d player(s) and %d match(es) for %s", len(parsed.Players), len(parsed.Matches), tournament.BraacketID)
	if err := s.repo.RewriteTournamentData(tournament.ID, attemptID, parsed); err != nil {
		return finishFailure(err.Error())
	}
	if err := s.repo.FinalizeAttempt(FinalizeAttemptParams{
		TournamentID: tournament.ID,
		AttemptID:    attemptID,
		Status:       "succeeded",
		Retryable:    false,
		RequestCount: requestCount,
		PagesFetched: pagesFetched,
		HTTPStatuses: statuses,
	}); err != nil {
		return err
	}
	log.Printf("[sync] Imported %s successfully", s.describeTournament(tournament))
	return s.repo.IncrementRunCounter(runID, "imported_count", 1)
}

func (s *Service) fetchTournamentPage(runID int, tournamentID int, attemptID int, url string, pageType string, referer string) (FetchOutcome, error) {
	outcome := s.session.FetchHTML(url, referer)
	if err := s.repo.StoreSourcePage(runID, &tournamentID, &attemptID, url, pageType, outcome.Status, outcome.AntiBotClass, outcome.ErrorMessage, outcome.HTML); err != nil {
		return outcome, err
	}
	if !outcome.OK {
		if outcome.ErrorMessage != nil {
			return outcome, fmt.Errorf(*outcome.ErrorMessage)
		}
		return outcome, fmt.Errorf("request failed for %s", url)
	}
	return outcome, nil
}

func (s *Service) fetchPlayerPages(runID int, tournamentID int, attemptID int, basePlayersURL string, referer string, braacketID string) ([]string, []*int, int, int, *string, error) {
	rowsPerPage := 200
	htmlFragments := []string{}
	httpStatuses := []*int{}
	requestCount := 0
	pagesFetched := 0
	var lastFetchedURL *string
	totalPages := 1
	for page := 1; page <= totalPages; page += 1 {
		pageURL, err := buildDiscoveryPageURL(basePlayersURL, rowsPerPage, page)
		if err != nil {
			return htmlFragments, httpStatuses, requestCount, pagesFetched, lastFetchedURL, err
		}
		lastFetchedURL = &pageURL
		log.Printf("[sync] Fetching players page %d/%d for %s", page, totalPages, braacketID)
		outcome, err := s.fetchTournamentPage(runID, tournamentID, attemptID, pageURL, "players", referer)
		requestCount += outcome.AttemptCount
		httpStatuses = append(httpStatuses, outcome.Status)
		if outcome.OK {
			pagesFetched += 1
		}
		if err != nil {
			return htmlFragments, httpStatuses, requestCount, pagesFetched, lastFetchedURL, fmt.Errorf("missing players HTML for %s page %d: %w", braacketID, page, err)
		}
		htmlFragments = append(htmlFragments, *outcome.HTML)
		totalPages = maxInt(totalPages, ParseSearchPageCount(*outcome.HTML))
	}
	return htmlFragments, httpStatuses, requestCount, pagesFetched, lastFetchedURL, nil
}

func (s *Service) fetchMatchPages(runID int, tournamentID int, attemptID int, tournamentURL string, baseMatchesURL string, referer string, braacketID string) ([]string, []*int, int, int, error) {
	htmlFragments := []string{}
	httpStatuses := []*int{}
	requestCount := 0
	pagesFetched := 0

	basePage, err := s.fetchTournamentPage(runID, tournamentID, attemptID, baseMatchesURL, "matches", referer)
	requestCount += basePage.AttemptCount
	httpStatuses = append(httpStatuses, basePage.Status)
	if basePage.OK {
		pagesFetched += 1
	}
	if err != nil || basePage.HTML == nil {
		return htmlFragments, httpStatuses, requestCount, pagesFetched, fmt.Errorf("missing matches HTML for %s", braacketID)
	}
	htmlFragments = append(htmlFragments, *basePage.HTML)
	_, otherStageURLs := ParseMatchStageURLs(*basePage.HTML, tournamentURL)
	log.Printf("[sync] Fetching matches page for %s", braacketID)
	for _, stageURL := range otherStageURLs {
		log.Printf("[sync] Fetching additional stage page for %s: %s", braacketID, stageURL)
		stagePage, err := s.fetchTournamentPage(runID, tournamentID, attemptID, stageURL, "matches", baseMatchesURL)
		requestCount += stagePage.AttemptCount
		httpStatuses = append(httpStatuses, stagePage.Status)
		if stagePage.OK {
			pagesFetched += 1
		}
		if err != nil || stagePage.HTML == nil {
			return htmlFragments, httpStatuses, requestCount, pagesFetched, fmt.Errorf("missing stage matches HTML for %s", braacketID)
		}
		htmlFragments = append(htmlFragments, *stagePage.HTML)
	}
	return htmlFragments, httpStatuses, requestCount, pagesFetched, nil
}

func (s *Service) prepareQueueForProcessing() error {
	repairedQueuedImported, err := s.repo.RepairQueuedImportedState()
	if err != nil {
		return err
	}
	if repairedQueuedImported > 0 {
		log.Printf("[sync] Repaired %d queued tournament(s) that already had imported data", repairedQueuedImported)
	}
	requeuedInProgress, err := s.repo.RequeueInProgress()
	if err != nil {
		return err
	}
	if requeuedInProgress > 0 {
		log.Printf("[sync] Requeued %d in-progress tournament(s)", requeuedInProgress)
	} else {
		log.Printf("[sync] Found no in-progress tournaments")
	}
	return nil
}

func (s *Service) describeTournament(tournament *TournamentRecord) string {
	if tournament == nil {
		return ""
	}
	if tournament.Name.Valid && tournament.Name.String != "" {
		return fmt.Sprintf("%s (%s)", tournament.BraacketID, tournament.Name.String)
	}
	return tournament.BraacketID
}

func forceSuffix(force bool) string {
	if force {
		return " [force]"
	}
	return ""
}

func valueOrEmpty(value *string, fallback string) string {
	if value == nil {
		return fallback
	}
	return *value
}

func maxInt(left int, right int) int {
	if left > right {
		return left
	}
	return right
}
