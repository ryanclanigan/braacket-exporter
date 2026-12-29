package main

import (
	"braacketreplacement/internal/savedrankings"
	"errors"
	"fmt"
	"log"
	"time"
	_ "time/tzdata"
)

func nightlyParryTime(now time.Time) time.Time {
	return time.Date(now.Year(), now.Month(), now.Day(), 23, 55, 0, 0, now.Location())
}

func runNightlyParry(location *time.Location, leagues []*app) {
	next := nightlyParryTime(time.Now().In(location))
	log.Printf("Nightly Parry sync scheduled for 11:55 p.m. America/Denver")
	for {
		timer := time.NewTimer(time.Until(next))
		<-timer.C
		if err := syncNightlyBatch(next, leagues); err != nil {
			log.Printf("Nightly Parry sync: %v", err)
		}
		// Compute the next wall-clock time after each run, including across DST.
		now := time.Now().In(location)
		today := nightlyParryTime(now)
		if today.After(next) && now.Before(today) {
			next = today
		} else {
			next = today.AddDate(0, 0, 1)
		}
	}
}

// Both leagues share the import lock. Import main first so amateur sees
// tonight's event pages, then publish only after both passes have finished.
func syncNightlyBatch(scheduled time.Time, leagues []*app) error {
	if len(leagues) == 0 {
		return nil
	}
	lock := leagues[0].syncLock()
	lock.Lock()
	defer lock.Unlock()
	var problems []error
	successful := make(map[*app]bool)
	for _, a := range leagues {
		ran, err := a.syncParryNightlyLocked(scheduled)
		successful[a] = ran && err == nil
		if err != nil {
			problems = append(problems, fmt.Errorf("%s import: %w", a.league(), err))
		}
	}
	for _, a := range leagues {
		if _, err := a.refreshRankingsLocked(successful[a]); err != nil {
			problems = append(problems, fmt.Errorf("%s rankings: %w", a.league(), err))
		}
	}
	return errors.Join(problems...)
}

func (a *app) syncParryNightlyLocked(scheduled time.Time) (bool, error) {
	runner, err := a.newManagedSyncRunner()
	if err != nil {
		return false, err
	}
	defer runner.repo.Close()
	started, err := runner.repo.ParrySeriesStartedSince(scheduled)
	if err != nil || started {
		return false, err
	}
	imported, err := a.importSeriesLocked(runner)
	log.Printf("Nightly Parry sync (%s) imported %d event(s)", a.league(), imported)
	return true, err
}

func (a *app) importSeriesLocked(runner *managedSyncRunner) (int, error) {
	service, err := openSavedRankingService(a.dbPath, a.league())
	if err != nil {
		return 0, err
	}
	defer service.Close()
	var problems []error
	imported, err := runner.service.SyncParrySeriesReporting(func(date, name string, doubles bool) {
		if doubles && !standardDoubles(name) {
			return
		}
		if err := service.QueueImport(date, name, doubles); err != nil {
			problems = append(problems, fmt.Errorf("queue snapshot refresh for %q: %w", name, err))
		}
	})
	a.invalidateImportedRankings(imported)
	return imported, errors.Join(err, errors.Join(problems...))
}

func (a *app) refreshRankingsLocked(includeDefault bool) (int, error) {
	service, err := openSavedRankingService(a.dbPath, a.league())
	if err != nil {
		return 0, err
	}
	defer service.Close()
	ids, err := service.RefreshIDs(includeDefault)
	if err != nil {
		return 0, err
	}
	var problems []error
	refreshed := 0
	for _, id := range ids {
		if err := a.refreshRankingLocked(service, id); err != nil {
			problems = append(problems, fmt.Errorf("snapshot %d: %w", id, err))
			continue
		}
		refreshed++
	}
	if refreshed > 0 {
		a.exportCache.mu.Lock()
		a.exportCache.expires = time.Time{}
		a.exportCache.mu.Unlock()
		log.Printf("Refreshed %d %s ranking snapshot(s)", refreshed, a.league())
	}
	return refreshed, errors.Join(problems...)
}

func (a *app) refreshRankingLocked(service *savedrankings.Service, id int) error {
	entry, err := service.Get(id)
	if err != nil {
		return err
	}
	snapshot, err := a.computeSavedRankingSnapshotLocked(snapshotQuery(entry))
	if err != nil {
		return err
	}
	if len(entry.Snapshot.Doubles) > 0 && len(snapshot.Doubles) == 0 {
		return errors.New("doubles unavailable, keeping saved snapshot")
	}
	_, err = service.UpdateAutoRefreshSnapshot(entry.ID, snapshot)
	return err
}

func (a *app) invalidateImportedRankings(imported int) {
	if imported > 0 {
		a.cache.mu.Lock()
		clear(a.cache.items)
		a.cache.mu.Unlock()
	}
}
